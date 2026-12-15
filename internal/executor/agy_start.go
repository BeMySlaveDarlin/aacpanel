package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/launcher"
	"aacpanel/internal/observer"
	"aacpanel/internal/schema"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

// agyHomeOf resolves the agy data directory for a project: the bound account's
// home when one is named, or the contour's listed home (including ~/.gemini
// for the personal contour alone). Working contours without an agy account
// never fall back to ~/.gemini.
func agyHomeOf(p project) (registry.AgyHome, bool) {
	if a := p.Account; a != nil {
		return registry.AgyHome{Dir: p.ConfigDir, Contour: a.Contour, Account: a.Name}, true
	}
	if p.ConfigDir == "" {
		return registry.ListedAgyHome(p.Contour)
	}
	return registry.AgyHomeOf(p.ConfigDir)
}

func agyHomeSaid(h registry.AgyHome) string {
	if h.Account == "" {
		return "contour " + h.Contour
	}
	return fmt.Sprintf("account %s of contour %s", h.Account, h.Contour)
}

func (e *Executor) agyOpen(ctx context.Context, p project, a launcher.AgyParams, warns []string, replaceConv string) (string, launcher.Report, string, error) {
	if err := served(schema.AgentAgy); err != nil {
		return "", launcher.Report{}, "", err
	}
	owner, recoverFrom, err := e.openOwner(p.OpenedBy, replaceConv)
	if err != nil {
		return "", launcher.Report{}, "", err
	}
	detail, rep, _, err := e.openAgy(ctx, p, a, warns, owner, sessionintent.First, false)
	return detail, rep, recoverFrom, err
}

func resolveAgyHome(p project) (registry.AgyHome, error) {
	home, ok := agyHomeOf(p)
	if !ok && home.Contour == "" {
		return home, fmt.Errorf("the start of %s names no account, config directory or contour, so agy has no "+
			"home to start it in: ~/.gemini stands for the personal contour alone", p.Path)
	}
	if !ok {
		return home, fmt.Errorf("contour %s has no agy account or home — %s names none for it — so agy refuses "+
			"to start a session of %s; ~/.gemini stands for the personal contour alone",
			home.Contour, registry.AgyHomesEnv, p.Path)
	}
	return home, nil
}

type agyStartOpts struct {
	resume       string
	fork         bool
	switchedFrom string
	home         *registry.AgyHome
}

func (e *Executor) openAgy(ctx context.Context, p project, a launcher.AgyParams, warns []string, owner stream.SessionOwner, intentKey string, keepIntent bool, opts ...agyStartOpts) (string, launcher.Report, string, error) {
	if err := served(schema.AgentAgy); err != nil {
		return "", launcher.Report{}, "", err
	}
	var opt agyStartOpts
	if len(opts) > 0 {
		opt = opts[0]
	}
	if p.Codex != nil {
		if err := schema.CheckAgyStart(*p.Codex); err != nil {
			return "", launcher.Report{}, "", err
		}
		if p.Codex.Model != "" {
			a.Model = p.Codex.Model
		}
		if p.Codex.Effort != "" {
			a.Effort = p.Codex.Effort
		}
	}
	var (
		home registry.AgyHome
		err  error
	)
	if opt.home != nil {
		home = *opt.home
	} else {
		home, err = resolveAgyHome(p)
		if err != nil {
			return "", launcher.Report{}, "", err
		}
	}
	if owner.Conversation != "" {
		// A Gemini helper always runs on its ACP holder (stream); a fresh open
		// waits for its parent's letter rather than a map or saved opening message,
		// while a conversion keeps its composed handoff intent.
		a.Transport = launcher.TransportStream
		a.RemoteControl = nil
		if !keepIntent {
			a.Intent = ""
			intentKey = ""
		}
	}
	if a.Transport == "" {
		a.Transport = launcher.TransportStream
	}
	if a.Transport != launcher.TransportStream && a.Transport != launcher.TransportTmux {
		return "", launcher.Report{}, "", fmt.Errorf("agy transport %q is neither %s nor %s", a.Transport, launcher.TransportStream, launcher.TransportTmux)
	}
	var rc *bool
	if a.Transport == launcher.TransportTmux {
		rc = a.RemoteControl
	}
	mode := a.ACPMode()
	if a.PermissionMode != "" && mode == "" {
		return "", launcher.Report{}, "", fmt.Errorf("agy has no permission mode %q", a.PermissionMode)
	}
	if owner.Conversation != "" && mode == "" {
		// A Gemini helper starts in auto mode by default when the map leaves
		// agyPermissionMode unset so it can work autonomously for its parent.
		mode = agy.ModeAuto
	}
	bin, err := launcherPath()
	if err != nil {
		return "", launcher.Report{}, "", err
	}
	name := p.RC
	if name == "" {
		name = p.Session
	}
	var specOwner *stream.SessionOwner
	if owner.Conversation != "" {
		o := owner
		specOwner = &o
	}
	spec := launcher.Spec{
		Dir:                 p.Path,
		Session:             name,
		Resume:              opt.resume,
		Launch:              p.Launch,
		ConfigDir:           home.Dir,
		Parent:              p.Parent,
		Role:                p.Role,
		IntentKey:           intentKey,
		ReplaceConversation: p.ReplaceConversation,
		ReplaceTmux:         p.ReplaceTmux,
		Agy: &launcher.AgySpec{
			Home:          home.Dir,
			Contour:       home.Contour,
			Transport:     a.Transport,
			Model:         a.Model,
			Effort:        a.Effort,
			Mode:          mode,
			RemoteControl: rc,
			Intent:        a.Intent,
			Owner:         specOwner,
			PanelTools:    a.PanelTools,
			Fork:          opt.fork,
			SwitchedFrom:  opt.switchedFrom,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "starting agy session", e.memory.Session, spec)
	if err != nil {
		return "", launcher.Report{}, "", err
	}
	if err := keepAgyOwner(rep, home.Contour, owner); err != nil {
		return describeConsole(rep), rep, home.Dir, err
	}
	detail := fmt.Sprintf("session %s started in agy (%s)", rep.Session, agyHomeSaid(home))
	if rep.Intent != "" {
		detail += "; opening message: " + shortIntent(rep.Intent)
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	return detail, rep, home.Dir, nil
}

func keepAgyOwner(rep launcher.Report, contour string, owner stream.SessionOwner) error {
	if owner.Conversation == "" || rep.Conversation == "" {
		return nil
	}
	if err := stream.KeepOpened(rep.Conversation, stream.OpenedSession{
		SessionOwner: owner,
		Session:      rep.Session,
		SessionID:    rep.Conversation,
		Agent:        agy.Agent,
		Profile:      contour,
	}); err != nil {
		return fmt.Errorf("session %s started, but its opening session was not recorded: %w", rep.Session, err)
	}
	return nil
}

func agyResumeHome(req action.Request, p *project) (registry.AgyHome, error) {
	if a := req.Account; a != nil {
		agent, err := agentOf(a.Contour, a.Agent)
		if err != nil {
			return registry.AgyHome{}, err
		}
		home := registry.AgyHome{Dir: agent.Account(a.Name), Contour: a.Contour, Account: a.Name}
		if info, err := os.Stat(home.Dir); err != nil || !info.IsDir() {
			return home, fmt.Errorf("the home of account %q of contour %s is not found: create the account again",
				a.Name, a.Contour)
		}
		return home, nil
	}
	if p != nil {
		home, ok := agyHomeOf(*p)
		if ok {
			return home, nil
		}
		if home.Contour == "" {
			return home, fmt.Errorf("the resume of %s names no account, config directory or contour: ~/.gemini stands for the personal contour alone", p.Path)
		}
		return home, fmt.Errorf("contour %s has no agy account or home — %s names none for it — and ~/.gemini stands for the personal contour alone",
			home.Contour, registry.AgyHomesEnv)
	}
	if home, ok := registry.ListedAgyHome(req.Contour); ok {
		return home, nil
	}
	for _, h := range registry.AccountHomes(schema.AgentAgy) {
		if h.Contour == req.Contour {
			return registry.AgyHome{Contour: req.Contour}, fmt.Errorf("contour %s keeps agy in the homes of its accounts, and the map binds none "+
				"to it or to the project conversation %s ran in: bind an account of agy there, then resume it", req.Contour, req.Resume)
		}
	}
	return registry.AgyHome{Contour: req.Contour}, fmt.Errorf("contour %s has no agy home — %s names none for it — so the panel has no "+
		"home to resume conversation %s in; ~/.gemini stands for the personal contour alone", req.Contour, registry.AgyHomesEnv, req.Resume)
}

func (e *Executor) agyResume(ctx context.Context, req action.Request) (string, string, error) {
	if err := served(schema.AgentAgy); err != nil {
		return "", "", err
	}
	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()

	var (
		p      *project
		dir    string
		name   = req.Target
		parent = req.Parent
		a      launcher.AgyParams
		warns  []string
		launch []byte
		roleOp *action.OpenRole
		opened string
	)
	if req.Project != nil {
		want := *req.Project
		if req.ResumeAt != nil {
			reloc, err := resumeDirectory(req.ResumeAt)
			if err != nil {
				return "", "", err
			}
			want.Path = reloc
		}
		chosen, err := chooseProject(req.Target, &want)
		if err != nil {
			return "", "", err
		}
		p = &chosen
		dir = chosen.Path
		if chosen.Session != "" {
			name = chosen.Session
		}
		if parent == "" {
			parent = chosen.Parent
		}
		launch = chosen.Launch
		roleOp = chosen.Role
		opened = chosen.OpenedBy
		a, warns = launcher.ParseAgy(chosen.Launch)
	} else {
		if req.ResumeAt != nil {
			reloc, err := resumeDirectory(req.ResumeAt)
			if err != nil {
				return "", "", err
			}
			dir = reloc
		}
		if dir == "" {
			if chosen, err := chooseProject(req.Target, nil); err == nil {
				dir = chosen.Path
				if name == "" {
					name = chosen.Session
				}
				launch = chosen.Launch
				a, warns = launcher.ParseAgy(chosen.Launch)
			}
		}
	}
	if dir == "" {
		return "", "", fmt.Errorf("resuming agy conversation %s needs a project directory", req.Resume)
	}
	var dirErr error
	dir, dirErr = checkProjectDir(dir)
	if dirErr != nil {
		return "", "", dirErr
	}
	dir = filepath.Clean(dir)

	home, err := agyResumeHome(req, p)
	if err != nil {
		return "", "", err
	}
	if err := agy.CheckRoot(ctx, home.Dir, req.Resume); err != nil {
		return "", "", err
	}
	owner, err := e.resumedOpening(req.Resume, opened)
	if err != nil && opened != "" {
		return "", "", err
	}
	if opened == "" {
		owner = stream.SessionOwner{}
	}

	mode := a.ACPMode()
	if a.PermissionMode != "" && mode == "" {
		return "", "", fmt.Errorf("agy has no permission mode %q", a.PermissionMode)
	}
	if owner.Conversation != "" && mode == "" {
		mode = agy.ModeAuto
	}
	intentKey := sessionintent.First
	intent := a.Intent
	if req.Silent || owner.Conversation != "" {
		intentKey = ""
		intent = ""
	}
	if name == "" {
		name = filepath.Base(dir)
	}
	bin, err := launcherPath()
	if err != nil {
		return "", "", err
	}
	transport := a.Transport
	if transport == "" || owner.Conversation != "" || req.Fork {
		transport = launcher.TransportStream
	}
	var rc *bool
	if transport == launcher.TransportTmux {
		rc = a.RemoteControl
	}
	var specOwner *stream.SessionOwner
	if owner.Conversation != "" {
		o := owner
		specOwner = &o
	}
	spec := launcher.Spec{
		Dir:       dir,
		Session:   name,
		Resume:    req.Resume,
		Launch:    launch,
		ConfigDir: home.Dir,
		Parent:    parent,
		Role:      roleOp,
		IntentKey: intentKey,
		Agy: &launcher.AgySpec{
			Home:          home.Dir,
			Contour:       home.Contour,
			Transport:     transport,
			Model:         a.Model,
			Effort:        a.Effort,
			Mode:          mode,
			RemoteControl: rc,
			Intent:        intent,
			Owner:         specOwner,
			PanelTools:    a.PanelTools,
			Fork:          req.Fork,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "resuming agy session", e.memory.Session, spec)
	if err != nil {
		return "", "", err
	}
	if err := keepAgyOwner(rep, home.Contour, owner); err != nil {
		return describeConsole(rep), rep.Session, err
	}
	var detail string
	if req.Fork {
		detail = fmt.Sprintf("session %s forked in agy (%s) from %s to %s in %s", rep.Session, agyHomeSaid(home), req.Resume, rep.Conversation, dir)
	} else {
		clearSuperseded(req.Resume)
		detail = fmt.Sprintf("session %s resumed in agy (%s), conversation %s", rep.Session, agyHomeSaid(home), req.Resume)
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	return detail, rep.Session, nil
}

func (e *Executor) agyClose(ctx context.Context, sum agy.Summary, conversation string, sleeping bool, caller string) (detail string, err error) {
	if conversation != "" && conversation != sum.SessionID {
		return "", fmt.Errorf("session %s runs conversation %s, not %s: a close closes only the conversation it names",
			sum.Name, sum.SessionID, conversation)
	}
	if sleeping {
		start, present := procStart(sum.PID)
		if !present {
			return "", fmt.Errorf("the process of session %s is gone", sum.Name)
		}
		owner := observer.Owner{Session: sum.Name, Conversation: sum.SessionID, PID: sum.PID, Start: start, Agy: true}
		defer func() {
			if err != nil {
				err = errors.Join(err, e.Observers().SetAlarmsSleeping(owner, false))
			}
		}()
		if err = e.Observers().SetAlarmsSleeping(owner, true); err != nil {
			return "", err
		}
	}
	if agyFrozen(sum) {
		if _, err := e.agySleep(ctx, sum, sum.SessionID, false); err != nil {
			return "", err
		}
	}
	// Self-close from MCP session_close (names its own conversation, not sleeping,
	// no parent caller) lets the current turn return the tool result before exit.
	// A superseded source being closed from the panel passes its conversation only
	// to disambiguate it from the replacement, so it must close right away.
	afterTurn := conversation != "" && !sleeping && caller == "" && !isSupersededProcess(sum.SessionID, agyPID(sum))
	if afterTurn {
		if st, serr := agyState(ctx, sum); serr == nil && !st.Busy {
			afterTurn = false
		}
	}
	if _, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpClose, AfterTurn: afterTurn, DropPending: !sleeping}); err != nil {
		return "", fmt.Errorf("session %s was not closed: %w", sum.Name, err)
	}
	if afterTurn {
		return fmt.Sprintf("session %s closes at the end of this turn", sum.Name), nil
	}
	if err := e.waitAgyGone(ctx, sum.Holder, sum.PID); err != nil {
		return "", fmt.Errorf("session %s did not finish closing: %w", sum.Name, err)
	}
	if !sleeping {
		agy.ClearPending(sum.SessionID)
	}
	clearSuperseded(sum.SessionID)
	return fmt.Sprintf("session %s closed gracefully", sum.Name), nil
}

func (e *Executor) agyKill(ctx context.Context, sum agy.Summary) (string, error) {
	if agyFrozen(sum) {
		_, _ = e.agySleep(ctx, sum, sum.SessionID, false)
	}
	if sum.PID > 0 {
		if err := e.signal(sum.PID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return "", fmt.Errorf("could not send KILL to agy %d of session %s: %w", sum.PID, sum.Name, err)
		}
	}
	if sum.Holder > 0 && sum.Holder != sum.PID {
		if err := e.signal(sum.Holder, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return "", fmt.Errorf("could not send KILL to holder %d of session %s: %w", sum.Holder, sum.Name, err)
		}
	}
	wait := func(pid int) bool {
		return pid <= 0 || e.waitGone(ctx, pid, 5*time.Second)
	}
	if !wait(sum.PID) || !wait(sum.Holder) {
		return "", fmt.Errorf("session %s: holder %d / agy %d survived KILL — look on the host", sum.Name, sum.Holder, sum.PID)
	}
	_ = os.Remove(stream.StatePath(sum.SessionID))
	_ = os.Remove(stream.SocketPath(sum.SessionID))
	agy.ClearPending(sum.SessionID)
	clearSuperseded(sum.SessionID)
	return fmt.Sprintf("session %s killed", sum.Name), nil
}

func (e *Executor) waitAgyGone(ctx context.Context, holderPID, childPID int) error {
	poll := e.poll
	if poll <= 0 {
		poll = 50 * time.Millisecond
	}
	wait := e.soft
	if wait <= 0 {
		wait = softWait
	}
	deadline := time.Now().Add(wait)
	for {
		holderGone := holderPID <= 0 || !procExists(holderPID)
		childGone := childPID <= 0 || !procExists(childPID)
		if holderGone && childGone {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("holder %d / agy %d still running after %s", holderPID, childPID, wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func procExists(pid int) bool {
	_, err := os.Stat(filepath.Join(procDir(), fmt.Sprint(pid)))
	return err == nil
}
