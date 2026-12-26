package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/historymove"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

var (
	convertIntentRetries = 3
	convertIntentBackoff = 250 * time.Millisecond
)

type convertSource struct {
	agent     string
	name      string
	conv      string
	pid       int
	codexHome string
	tmuxName  string
	place     mcp.Place
	parent    string
	owner     stream.SessionOwner
	ownerKey  string
	isCodex   bool
	closeFunc func(context.Context) (string, error)
	killFunc  func(context.Context) (string, error)
}

// Convert opens the target agent on a stream/daemon transport first, carries
// over the session's name, parent, opener, role, checklist and children across
// agent config dirs, and closes the old session only once the replacement is
// live so a failed open never leaves zero sessions. While the old session is
// shutting down (or if close and kill both fail), its conversation is marked
// superseded on disk so name-addressed actions resolve to the replacement while
// conversation-addressed close and kill still reach the old session.
func (e *Executor) Convert(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	if req.Kind != action.SessionConvert {
		return "", "", nil, fmt.Errorf("Convert handles only %s, not %s", action.SessionConvert, req.Kind)
	}
	if req.Project == nil {
		return "", "", nil, fmt.Errorf("session %s conversion needs its mapped project", req.Target)
	}
	if !e.restarting.take(req.Target) {
		return "", "", nil, fmt.Errorf("session %s is being restarted or converted already", req.Target)
	}
	defer e.restarting.give(req.Target)
	defer markRestarting(req.Target)()

	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()

	p, err := chooseProject(req.Target, req.Project)
	if err != nil {
		return "", "", nil, err
	}
	if err := historymove.Pending(registry.ConfigDirs(), p.Path); err != nil {
		return "", "", nil, err
	}

	targetAgent := action.LaunchAgent(p.Launch)
	if err := served(targetAgent); err != nil {
		return "", "", nil, err
	}

	// Conversions always open the replacement on the stream (or codex daemon)
	// so the target reports a real conversation id for child ownership transfer
	// and never collides with an outgoing tmux session name while opening first.
	var (
		codexParams launcher.CodexParams
		codexWarns  []string
		agyParams   launcher.AgyParams
		agyWarns    []string
		newCfgDir   string
	)
	switch targetAgent {
	case schema.AgentCodex:
		codexParams, codexWarns = launcher.ParseCodex(p.Launch)
		codexParams.Transport = launcher.CodexInDaemon
		home, err := resolveCodexHome(p)
		if err != nil {
			return "", "", nil, err
		}
		if e.codex == nil || e.codex.Ensure(home) == nil {
			return "", "", nil, fmt.Errorf("the executor keeps no link to the codex home %s", home.Dir)
		}
		newCfgDir = home.Dir
	case schema.AgentAgy:
		agyParams, agyWarns = launcher.ParseAgy(p.Launch)
		if agyParams.Transport != "" && agyParams.Transport != launcher.TransportStream && agyParams.Transport != launcher.TransportTmux {
			return "", "", nil, fmt.Errorf("agy transport %q is neither %s nor %s", agyParams.Transport, launcher.TransportStream, launcher.TransportTmux)
		}
		if agyParams.PermissionMode != "" && agyParams.ACPMode() == "" {
			return "", "", nil, fmt.Errorf("agy has no permission mode %q", agyParams.PermissionMode)
		}
		agyParams.Transport = launcher.TransportStream
		agyParams.RemoteControl = nil
		home, err := resolveAgyHome(p)
		if err != nil {
			return "", "", nil, err
		}
		newCfgDir = home.Dir
	default:
		if err := claudeHomed(p); err != nil {
			return "", "", nil, err
		}
		p.Launch, err = forceLaunchTransport(p.Launch, launcher.TransportStream)
		if err != nil {
			return "", "", nil, err
		}
		newCfgDir = p.ConfigDir
		if newCfgDir == "" {
			home, _ := os.UserHomeDir()
			newCfgDir = registry.DefaultConfig(home)
		}
	}

	src, err := e.locateConvertSource(ctx, req, targetAgent, p.Parent)
	if err != nil {
		return "", "", nil, err
	}

	oldRole := role.Read(role.Dir(), src.place, src.name)
	var oldChecklist *checklist.Checklist
	if src.isCodex {
		oldChecklist = checklist.ReadThread(checklist.Dir(), src.conv)
	} else {
		oldChecklist = checklist.Read(checklist.Dir(), src.place, src.name)
	}
	oldChecklistBinding := mcp.Binding{Place: src.place, Name: src.name, SessionID: src.conv, Codex: src.isCodex}

	if src.parent != "" {
		p.Parent = src.parent
	} else if p.Parent == "" && src.owner.Name != "" {
		p.Parent = src.owner.Name
	}
	p.ReplaceConversation = src.conv
	p.ReplaceTmux = src.tmuxName

	// Write the carried-over role before launching Claude or Gemini so the new
	// process reads it on its initial MCP handshake. Snapshot any existing role
	// at that target key so a failed open or a different chosen name restores it
	// instead of erasing an earlier session's role.
	expectedPlace := mcp.Place{ConfigDir: newCfgDir, Dir: p.Path}
	var prevTargetRole *role.Role
	preWroteRole := false
	if oldRole != nil && targetAgent != schema.AgentCodex && role.File(expectedPlace, p.Session) != role.File(src.place, src.name) {
		prevTargetRole = role.Read(role.Dir(), expectedPlace, p.Session)
		if err := role.WriteCopy(role.Dir(), oldRole, expectedPlace, p.Session); err == nil {
			preWroteRole = true
		}
	}
	restorePreWrittenRole := func() error {
		if !preWroteRole {
			return nil
		}
		if prevTargetRole != nil {
			return role.WriteCopy(role.Dir(), prevTargetRole, expectedPlace, p.Session)
		}
		return role.Remove(role.Dir(), expectedPlace, p.Session)
	}

	var (
		openDetail string
		newName    string
		newConv    string
		newPID     int
		live       bool
		openErr    error
		warns      []string
	)
	switch targetAgent {
	case schema.AgentCodex:
		var link *codex.Link
		openDetail, newName, newConv, newCfgDir, link, openErr = e.openCodex(ctx, p, codexParams, codexWarns, src.owner, "", true)
		if openErr == nil {
			live = true
		} else if newConv != "" && link != nil {
			if errors.Is(openErr, codex.ErrFirstMessage) && link.Held(newConv) && codexParams.Intent != "" {
				if retryErr := deliverCodexIntent(ctx, link, newConv, launcher.OpeningMessage("", codexParams.Intent)); retryErr == nil {
					live = true
					openErr = nil
					openDetail = fmt.Sprintf("session %s started in the codex daemon; opening message: %s", newName, shortIntent(codexParams.Intent))
					warns = append(warns, codexWarns...)
				} else {
					openErr = fmt.Errorf("the opening handoff message did not reach %s after retries: %w", newName, retryErr)
					if _, closeErr := link.Close(ctx, newConv); closeErr != nil {
						openErr = fmt.Errorf("%w; incomplete replacement %s could not be closed: %v", openErr, newName, closeErr)
					}
				}
			} else if link.Held(newConv) {
				live = true
				if openDetail == "" {
					openDetail = fmt.Sprintf("session %s started in the codex daemon", newName)
				}
				warns = append(warns, openErr.Error())
			} else if _, closeErr := link.Close(ctx, newConv); closeErr != nil {
				openErr = fmt.Errorf("%w; incomplete replacement %s could not be closed: %v", openErr, newName, closeErr)
			}
		}
	case schema.AgentAgy:
		var rep launcher.Report
		openDetail, rep, newCfgDir, openErr = e.openAgy(ctx, p, agyParams, agyWarns, src.owner, "", true)
		newName, newConv, newPID = rep.Session, rep.Conversation, rep.Agent
		if openErr == nil {
			live = true
		} else if rep.Session != "" {
			live = true
			warns = append(warns, openErr.Error())
		}
	default:
		var rep launcher.Report
		openDetail, rep, openErr = e.openClaude(ctx, p, src.owner, "")
		newName, newConv, newPID = rep.Session, rep.Conversation, rep.Agent
		if openErr == nil {
			live = true
		} else if rep.Session != "" {
			live = true
			warns = append(warns, openErr.Error())
		}
	}
	if !live {
		if err := restorePreWrittenRole(); err != nil {
			openErr = fmt.Errorf("%w; existing target role could not be restored: %v", openErr, err)
		}
		return "", "", nil, fmt.Errorf("session %s stays open: the new %s session did not start: %w", src.name, targetAgent, openErr)
	}

	// Mark the outgoing conversation superseded immediately so name-addressed
	// actions resolve to the live replacement throughout gentle close and after
	// any close failure or executor restart.
	var markErr error
	if src.isCodex {
		markErr = markSupersededCodex(src.conv, src.codexHome)
	} else {
		markErr = markSupersededProcess(src.conv, src.pid)
	}
	if markErr != nil {
		warns = append(warns, "the outgoing session could not be marked superseded: "+markErr.Error())
	}

	newPlace := mcp.Place{ConfigDir: newCfgDir, Dir: p.Path}

	if oldRole != nil {
		if !preWroteRole || newName != p.Session || role.File(newPlace, newName) != role.File(expectedPlace, p.Session) {
			if err := role.WriteCopy(role.Dir(), oldRole, newPlace, newName); err != nil {
				warns = append(warns, "the role was not carried over: "+err.Error())
			}
			if preWroteRole && role.File(expectedPlace, p.Session) != role.File(newPlace, newName) {
				if err := restorePreWrittenRole(); err != nil {
					warns = append(warns, "the previous role under "+p.Session+" was not restored: "+err.Error())
				}
			}
		}
	}

	var dstChecklistBinding mcp.Binding
	if oldChecklist != nil {
		dstChecklistBinding = mcp.Binding{
			Place:     newPlace,
			Name:      newName,
			SessionID: newConv,
			PID:       newPID,
			Codex:     targetAgent == schema.AgentCodex,
			Agy:       targetAgent == schema.AgentAgy,
		}
		if _, err := checklist.Copy(checklist.Dir(), oldChecklist, dstChecklistBinding); err != nil {
			warns = append(warns, "the checklist was not carried over: "+err.Error())
		}
	}

	if newName != "" && newName != src.name {
		warns = append(warns, e.moveChildren(ctx, src.conv, src.name, newName)...)
	}
	ownership, passErr := stream.PassOwners(src.conv, stream.SessionOwner{Name: newName, Conversation: newConv})
	if passErr != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+passErr.Error())
	}

	closedDetail, closeErr := src.closeFunc(ctx)
	if closeErr != nil && src.killFunc != nil {
		gentleErr := closeErr
		killDetail, killErr := src.killFunc(ctx)
		if killErr == nil {
			closedDetail, closeErr = killDetail, nil
			warns = append(warns, fmt.Sprintf("gentle close of %s failed (%v); escalated to kill", src.name, gentleErr))
		} else {
			closeErr = fmt.Errorf("close failed (%w); kill escalation also failed (%v)", gentleErr, killErr)
		}
	}
	if closeErr != nil {
		return "", newName, ownership, fmt.Errorf("replacement %s (%s) started, but old session %s could not be closed: %w",
			newName, targetAgent, src.name, closeErr)
	}

	clearSuperseded(src.conv)
	var newOwnerKey string
	switch targetAgent {
	case schema.AgentCodex, schema.AgentAgy:
		newOwnerKey = newConv
	default:
		if newPID > 0 {
			newOwnerKey, _ = processOwnerKey(newPID)
		}
	}
	// Remove the replaced opening record once the replacement holds the same
	// parent so OpenedSessions and crew_status show only the live replacement.
	if src.owner.Conversation != "" && src.ownerKey != "" && newOwnerKey != "" && newOwnerKey != src.ownerKey &&
		stream.OwnerOf(newOwnerKey).Conversation == src.owner.Conversation {
		if err := os.Remove(stream.OpenedPath(src.ownerKey)); err != nil && !os.IsNotExist(err) {
			warns = append(warns, "the opening record under the old agent was not removed: "+err.Error())
		}
	}
	if oldRole != nil && role.File(src.place, src.name) != role.File(newPlace, newName) {
		if err := role.Remove(role.Dir(), src.place, src.name); err != nil {
			warns = append(warns, "the role under the old agent was not removed: "+err.Error())
		}
	}
	if oldChecklist != nil && checklist.FileFor(oldChecklistBinding) != checklist.FileFor(dstChecklistBinding) {
		if err := checklist.Remove(checklist.Dir(), oldChecklistBinding); err != nil {
			warns = append(warns, "the checklist under the old agent was not removed: "+err.Error())
		}
	}

	detail := fmt.Sprintf("converted %s (%s) to %s (%s): %s; %s", src.name, src.agent, newName, targetAgent, openDetail, closedDetail)
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, newName, ownership, nil
}

func deliverCodexIntent(ctx context.Context, link *codex.Link, threadID, text string) error {
	err := codex.ErrFirstMessage
	for attempt := 0; attempt < convertIntentRetries; attempt++ {
		if convertIntentBackoff > 0 {
			timer := time.NewTimer(convertIntentBackoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		// If the previous turn/start timed out on our side after the daemon
		// started the turn, retrying would send the handoff twice.
		hasTurn, checkErr := link.HasTurn(ctx, threadID)
		if checkErr == nil && hasTurn {
			return nil
		}
		if checkErr != nil {
			err = checkErr
			continue
		}
		_, err = link.Send(ctx, threadID, codex.Message{Text: text})
		if err == nil {
			return nil
		}
	}
	if hasTurn, checkErr := link.HasTurn(ctx, threadID); checkErr == nil && hasTurn {
		return nil
	}
	return err
}

func agyPID(sum agy.Summary) int {
	if sum.PID > 0 {
		return sum.PID
	}
	return sum.Holder
}

func markSupersededProcess(conv string, pid int) error {
	if stream.SupersededPath(conv) == "" {
		return nil
	}
	start, ok := procStart(pid)
	if pid <= 0 || !ok {
		return fmt.Errorf("session process %d is gone", pid)
	}
	return stream.WriteSuperseded(conv, stream.SupersededMark{PID: pid, Start: start})
}

func markSupersededCodex(conv, home string) error {
	if stream.SupersededPath(conv) == "" {
		return nil
	}
	if home == "" {
		return fmt.Errorf("codex thread %s has no home", conv)
	}
	return stream.WriteSuperseded(conv, stream.SupersededMark{CodexHome: home})
}

func clearSuperseded(conv string) {
	stream.ClearSuperseded(conv)
}

func isSupersededProcess(conv string, pid int) bool {
	mark, exists, err := stream.ReadSuperseded(conv)
	if !exists {
		return false
	}
	if err != nil || (mark.CodexHome == "" && (mark.PID <= 0 || mark.Start == "")) {
		stream.ClearSuperseded(conv)
		return false
	}
	if mark.CodexHome != "" {
		return false
	}
	if pid <= 0 {
		return false
	}
	if pid != mark.PID {
		stream.ClearSuperseded(conv)
		return false
	}
	start, ok := procStart(pid)
	if !ok || start != mark.Start {
		stream.ClearSuperseded(conv)
		return false
	}
	return true
}

func isSupersededCodex(th codex.Thread) bool {
	mark, exists, err := stream.ReadSuperseded(th.ID)
	if !exists {
		return false
	}
	if err != nil || (mark.CodexHome == "" && (mark.PID <= 0 || mark.Start == "")) {
		stream.ClearSuperseded(th.ID)
		return false
	}
	if mark.CodexHome == "" {
		return false
	}
	if th.Link != nil && mark.CodexHome != th.Link.Home() {
		return false
	}
	return true
}

// stopByConversation handles every SessionClose and SessionKill that names a
// conversation id across all agents (codex thread, agy stream, agy tmux, and
// Claude stream, frozen/sleeping stream, tmux and bg). It never falls back to a
// lookup by name: a lookup error is returned, and a conversation live nowhere
// succeeds as already stopped without touching any same-name session.
func (e *Executor) stopByConversation(ctx context.Context, req action.Request) (string, error) {
	conv := req.Conversation
	if e.codex != nil {
		if th, ok := e.codex.Thread(conv); ok {
			if req.Target != "" && req.Target != th.Name &&
				!slices.ContainsFunc(e.codex.Find(req.Target), func(t codex.Thread) bool { return t.ID == th.ID }) {
				return "", fmt.Errorf("conversation %s runs in session %s, not %s", conv, th.Name, req.Target)
			}
			if req.Kind == action.SessionKill && !isSupersededCodex(th) {
				return "", codexRefusal(th.Name)
			}
			if req.Sleeping {
				return "", fmt.Errorf("Codex threads do not sleep")
			}
			if err := e.checkCloseHome(th.Link.Directory(th.ID), th.Name, th.Link.Title(th.ID), isHelperID(th.ID), isSupersededCodex(th)); err != nil {
				return "", err
			}
			return e.codexClose(ctx, th)
		}
	}
	if _, err := os.ReadDir(stream.Dir()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reading stream state directory: %w", err)
	}
	if sum, ok := agy.ByConversation(conv); ok {
		if req.Target != "" && req.Target != sum.Name {
			return "", fmt.Errorf("conversation %s runs in session %s, not %s", conv, sum.Name, req.Target)
		}
		if err := e.checkCloseHome(sum.CWD, sum.Name, "", isHelperID(sum.SessionID), isSupersededProcess(sum.SessionID, agyPID(sum))); err != nil {
			return "", err
		}
		if req.Kind == action.SessionKill {
			return e.agyKill(ctx, sum)
		}
		return e.agyClose(ctx, sum, conv, req.Sleeping, req.Caller)
	}
	tmuxSessions, err := readAgyTmuxSessions()
	if err != nil {
		return "", err
	}
	for _, ts := range tmuxSessions {
		if ts.SessionID != conv {
			continue
		}
		if req.Target != "" && req.Target != ts.Name {
			return "", fmt.Errorf("conversation %s runs in session %s, not %s", conv, ts.Name, req.Target)
		}
		if err := e.checkCloseHome(ts.CWD, ts.Name, "", isHelperAgyTmux(ts), isSupersededProcess(ts.SessionID, ts.PID)); err != nil {
			return "", err
		}
		if req.Kind == action.SessionKill {
			return e.killAgyTmux(ctx, ts)
		}
		return e.agyTmuxClose(ctx, ts, conv, req.Sleeping)
	}
	sessions, err := allLiveSessions()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, s := range sessions {
		if s.SessionID != conv {
			continue
		}
		return e.stopLiveClaude(ctx, req, s)
	}
	// A Claude stream or tmux process started with --session-id may already be
	// running (or held) before its sessions/<pid>.json file appears.
	pids, err := claudePIDs()
	if err != nil {
		return "", err
	}
	for _, pid := range pids {
		args, aerr := procArgs(pid)
		if aerr != nil || stream.OneShot(pid, args) {
			continue
		}
		sum, held := stream.Held(conv, pid)
		if !held && claudeSessionIDArg(args) != conv {
			continue
		}
		name, _ := sessionName(pid)
		if name == "" && held {
			name = sum.Name
		}
		if name == "" {
			name = req.Target
		}
		return e.stopLiveClaude(ctx, req, liveSession{PID: pid, Name: name, SessionID: conv})
	}
	return fmt.Sprintf("conversation %s is not running", conv), nil
}

func (e *Executor) stopLiveClaude(ctx context.Context, req action.Request, s liveSession) (string, error) {
	if s.Kind == "bg" {
		return "", backgroundReadOnly(s.Name)
	}
	if req.Target != "" && req.Target != s.Name {
		return "", fmt.Errorf("conversation %s runs in session %s, not %s", req.Conversation, s.Name, req.Target)
	}
	proc, err := e.lookupAgentPID(s.PID, s.Name, s.SessionID)
	if err != nil {
		return "", err
	}
	if req.Kind == action.SessionKill {
		if proc.Home && !isSupersededProcess(s.SessionID, s.PID) {
			return "", fmt.Errorf(
				"session %s runs in the home directory — it is the host's main session, and it is not closed from here",
				proc.Session)
		}
		if onStream(s) && streamFrozen(s) {
			_, _ = e.sessionSleepLive(ctx, s, s.SessionID, false)
		}
		detail, err := e.killAgentProc(ctx, proc)
		if err == nil {
			stream.ClearPending(s.SessionID)
			clearSuperseded(s.SessionID)
		}
		return detail, err
	}
	return e.sessionCloseLive(ctx, s, proc, req.Conversation, req.Sleeping)
}

func claudeSessionIDArg(args []string) string {
	for i, a := range args {
		if a == "--session-id" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--session-id="); ok {
			return v
		}
	}
	return ""
}

func forceLaunchTransport(raw json.RawMessage, transport string) (json.RawMessage, error) {
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, fmt.Errorf("the launch parameters of the project were not read: %w", err)
		}
	}
	launch["transport"] = transport
	return json.Marshal(launch)
}

func (e *Executor) locateConvertSource(ctx context.Context, req action.Request, targetAgent, reqParent string) (convertSource, error) {
	if th, err := e.codexSession(req.Target); err != nil {
		return convertSource{}, err
	} else if th != nil {
		if targetAgent == schema.AgentCodex {
			return convertSource{}, fmt.Errorf("session %s already runs %s", th.Name, schema.AgentCodex)
		}
		if req.Conversation != "" && req.Conversation != th.ID {
			return convertSource{}, fmt.Errorf("session %s runs thread %s, not %s: conversion replaces only the thread it names", th.Name, th.ID, req.Conversation)
		}
		if th.Link.Closing(th.ID) {
			return convertSource{}, fmt.Errorf("session %s is already closing", th.Name)
		}
		terminals, err := codexTerminals(ctx, []string{th.ID})
		if err != nil {
			return convertSource{}, fmt.Errorf("the terminal of session %s was not checked: %w", th.Name, err)
		}
		if terminals[th.ID] != "" {
			return convertSource{}, fmt.Errorf("session %s runs in tmux: convert a Codex thread held by its daemon", th.Name)
		}
		parent := reqParent
		if settings, err := th.Link.RestartSettings(th.ID); err == nil && settings.Parent != "" {
			parent = settings.Parent
		}
		thread := *th
		return convertSource{
			agent:     schema.AgentCodex,
			name:      thread.Name,
			conv:      thread.ID,
			codexHome: thread.Link.Home(),
			place:     codexPlace(thread),
			parent:    parent,
			owner:     stream.OwnerOf(thread.ID),
			ownerKey:  thread.ID,
			isCodex:   true,
			closeFunc: func(ctx context.Context) (string, error) {
				return e.codexClose(ctx, thread)
			},
		}, nil
	}

	if sum, err := e.agySession(req.Target); err != nil {
		return convertSource{}, err
	} else if sum != nil {
		if targetAgent == schema.AgentAgy {
			return convertSource{}, fmt.Errorf("session %s already runs %s", sum.Name, schema.AgentAgy)
		}
		if req.Conversation != "" && req.Conversation != sum.SessionID {
			return convertSource{}, fmt.Errorf("session %s runs conversation %s, not %s: conversion replaces only the conversation it names",
				sum.Name, sum.SessionID, req.Conversation)
		}
		parent := sum.Parent
		if parent == "" {
			parent = reqParent
		}
		held := *sum
		return convertSource{
			agent:    schema.AgentAgy,
			name:     held.Name,
			conv:     held.SessionID,
			pid:      agyPID(held),
			place:    agyPlace(held),
			parent:   parent,
			owner:    stream.OwnerOf(held.SessionID),
			ownerKey: held.SessionID,
			closeFunc: func(ctx context.Context) (string, error) {
				return e.agyClose(ctx, held, held.SessionID, false, "convert")
			},
			killFunc: func(ctx context.Context) (string, error) {
				return e.agyKill(ctx, held)
			},
		}, nil
	}

	if ts, err := e.agyTmuxSession(req.Target); err != nil {
		return convertSource{}, err
	} else if ts != nil {
		if targetAgent == schema.AgentAgy {
			return convertSource{}, fmt.Errorf("session %s already runs %s", ts.Name, schema.AgentAgy)
		}
		if req.Conversation != "" && ts.SessionID != "" && req.Conversation != ts.SessionID {
			return convertSource{}, fmt.Errorf("session %s runs conversation %s, not %s: conversion replaces only the conversation it names",
				ts.Name, ts.SessionID, req.Conversation)
		}
		parent := ts.Parent
		if parent == "" {
			parent = reqParent
		}
		ownerKey, _ := processOwnerKey(ts.PID)
		owner := stream.SessionOwner{}
		if ownerKey != "" {
			owner = stream.OwnerOf(ownerKey)
		}
		if owner.Conversation == "" && ts.SessionID != "" {
			ownerKey = ts.SessionID
			owner = stream.OwnerOf(ts.SessionID)
		}
		conv := ts.SessionID
		if conv == "" {
			conv = req.Conversation
		}
		tmuxSess := *ts
		return convertSource{
			agent:    schema.AgentAgy,
			name:     tmuxSess.Name,
			conv:     conv,
			pid:      tmuxSess.PID,
			tmuxName: tmuxSess.Name,
			place:    tmuxSess.place(),
			parent:   parent,
			owner:    owner,
			ownerKey: ownerKey,
			closeFunc: func(ctx context.Context) (string, error) {
				return e.closeAgyTmux(ctx, tmuxSess)
			},
			killFunc: func(ctx context.Context) (string, error) {
				return e.killAgyTmux(ctx, tmuxSess)
			},
		}, nil
	}

	if targetAgent == schema.AgentClaude {
		return convertSource{}, fmt.Errorf("session %s already runs %s", req.Target, schema.AgentClaude)
	}
	proc, err := e.lookupAgent(req.Target)
	if err != nil {
		return convertSource{}, err
	}
	if err := runsConversation(req.Target, req.Conversation, "convert"); err != nil {
		return convertSource{}, err
	}
	s, err := findOneLiveSession(req.Target)
	if err != nil {
		return convertSource{}, err
	}
	if s.Kind == "bg" {
		return convertSource{}, backgroundReadOnly(req.Target)
	}
	place := placeOf(s)
	if place.ConfigDir == "" {
		home, _ := os.UserHomeDir()
		place.ConfigDir = registry.DefaultConfig(home)
	}
	tmuxName := ""
	if !onStream(s) {
		tmuxName = s.Name
	}
	ownerKey, _ := processOwnerKey(proc.Agent)
	owner := stream.SessionOwner{}
	if ownerKey != "" {
		owner = stream.OwnerOf(ownerKey)
	}
	return convertSource{
		agent:    schema.AgentClaude,
		name:     s.Name,
		conv:     s.SessionID,
		pid:      s.PID,
		tmuxName: tmuxName,
		place:    place,
		parent:   keptParent(proc.Agent, reqParent),
		owner:    owner,
		ownerKey: ownerKey,
		closeFunc: func(ctx context.Context) (string, error) {
			detail, err := e.closeClaudeSession(ctx, s, proc, !req.Anyway, true)
			if err == nil {
				stream.ClearPending(s.SessionID)
			}
			return detail, err
		},
		killFunc: func(ctx context.Context) (string, error) {
			if onStream(s) && streamFrozen(s) {
				_, _ = e.sessionSleepLive(ctx, s, s.SessionID, false)
			}
			detail, err := e.killAgentProc(ctx, proc)
			if err == nil {
				stream.ClearPending(s.SessionID)
			}
			return detail, err
		},
	}, nil
}
