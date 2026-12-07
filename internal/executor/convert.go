package executor

import (
	"context"
	"fmt"
	"os"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/historymove"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

type convertSource struct {
	agent     string
	name      string
	conv      string
	place     mcp.Place
	parent    string
	owner     stream.SessionOwner
	isCodex   bool
	closeFunc func(context.Context) (string, error)
}

// Convert closes a live session after its save-ready cycle and opens a new one
// under the target agent in req.Project.Launch, carrying over the session's
// name, parent, opener, role, checklist and children across agent config dirs.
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

	// Pre-validate the target agent's home and launch settings before closing
	// the live session so a misconfigured target never leaves the user with no
	// session at all.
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
		home, ok := codexHomeOf(p)
		if !ok && home.Contour == "" {
			return "", "", nil, fmt.Errorf("the start of %s names no account, config directory or contour, so codex has no "+
				"home to start it in: ~/.codex stands for the personal contour alone", p.Path)
		}
		if !ok {
			return "", "", nil, fmt.Errorf("contour %s has no codex home — %s names none for it — so codex has no daemon "+
				"to start a session of %s in", home.Contour, registry.CodexHomesEnv, p.Path)
		}
		if e.codex == nil || e.codex.Ensure(home) == nil {
			return "", "", nil, fmt.Errorf("the executor keeps no link to the codex home %s", home.Dir)
		}
		newCfgDir = home.Dir
	case schema.AgentAgy:
		agyParams, agyWarns = launcher.ParseAgy(p.Launch)
		home, ok := agyHomeOf(p)
		if !ok && home.Contour == "" {
			return "", "", nil, fmt.Errorf("the start of %s names no account, config directory or contour, so agy has no "+
				"home to start it in: ~/.gemini stands for the personal contour alone", p.Path)
		}
		if !ok {
			return "", "", nil, fmt.Errorf("contour %s has no agy account or home — %s names none for it — so agy refuses "+
				"to start a session of %s; ~/.gemini stands for the personal contour alone",
				home.Contour, registry.AgyHomesEnv, p.Path)
		}
		if agyParams.Transport != "" && agyParams.Transport != launcher.TransportStream && agyParams.Transport != launcher.TransportTmux {
			return "", "", nil, fmt.Errorf("agy transport %q is neither %s nor %s", agyParams.Transport, launcher.TransportStream, launcher.TransportTmux)
		}
		if agyParams.PermissionMode != "" && agyParams.ACPMode() == "" {
			return "", "", nil, fmt.Errorf("agy has no permission mode %q", agyParams.PermissionMode)
		}
		newCfgDir = home.Dir
	default:
		if err := claudeHomed(p); err != nil {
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
	}

	closedDetail, err := src.closeFunc(ctx)
	if err != nil {
		return "", "", nil, fmt.Errorf("the conversion stopped at closing, nothing was started: %w", err)
	}

	// Write the carried-over role before launching Claude or Gemini so the new
	// process reads it on its initial MCP handshake. If launch fails, the copy
	// is removed and the original role file stays untouched.
	expectedPlace := mcp.Place{ConfigDir: newCfgDir, Dir: p.Path}
	preWroteRole := false
	if oldRole != nil && targetAgent != schema.AgentCodex && role.File(expectedPlace, p.Session) != role.File(src.place, src.name) {
		if err := role.WriteCopy(role.Dir(), oldRole, expectedPlace, p.Session); err == nil {
			preWroteRole = true
		}
	}

	var (
		openDetail string
		newName    string
		newConv    string
		newPID     int
		openErr    error
	)
	switch targetAgent {
	case schema.AgentCodex:
		openDetail, newName, newConv, newCfgDir, openErr = e.openCodex(ctx, p, codexParams, codexWarns, src.owner, true)
	case schema.AgentAgy:
		var rep launcher.Report
		openDetail, rep, newCfgDir, openErr = e.openAgy(ctx, p, agyParams, agyWarns, src.owner, "", true)
		newName, newConv, newPID = rep.Session, rep.Conversation, rep.Agent
	default:
		var rep launcher.Report
		openDetail, rep, openErr = e.openClaude(ctx, p, src.owner, "")
		newName, newConv, newPID = rep.Session, rep.Conversation, rep.Agent
	}
	if openErr != nil {
		if preWroteRole {
			_ = role.Remove(role.Dir(), expectedPlace, p.Session)
		}
		return "", "", nil, fmt.Errorf("%s; the new %s session did not start: %w", closedDetail, targetAgent, openErr)
	}

	var warns []string
	newPlace := mcp.Place{ConfigDir: newCfgDir, Dir: p.Path}

	if oldRole != nil {
		if !preWroteRole || newName != p.Session || role.File(newPlace, newName) != role.File(expectedPlace, p.Session) {
			if err := role.WriteCopy(role.Dir(), oldRole, newPlace, newName); err != nil {
				warns = append(warns, "the role was not carried over: "+err.Error())
			} else if preWroteRole && role.File(expectedPlace, p.Session) != role.File(newPlace, newName) {
				_ = role.Remove(role.Dir(), expectedPlace, p.Session)
			}
		}
		if role.File(src.place, src.name) != role.File(newPlace, newName) {
			if err := role.Remove(role.Dir(), src.place, src.name); err != nil {
				warns = append(warns, "the role under the old agent was not removed: "+err.Error())
			}
		}
	}

	if oldChecklist != nil {
		dstBinding := mcp.Binding{
			Place:     newPlace,
			Name:      newName,
			SessionID: newConv,
			PID:       newPID,
			Codex:     targetAgent == schema.AgentCodex,
			Agy:       targetAgent == schema.AgentAgy,
		}
		if _, err := checklist.Copy(checklist.Dir(), oldChecklist, dstBinding); err != nil {
			warns = append(warns, "the checklist was not carried over: "+err.Error())
		} else if checklist.FileFor(oldChecklistBinding) != checklist.FileFor(dstBinding) {
			if err := checklist.Remove(checklist.Dir(), oldChecklistBinding); err != nil {
				warns = append(warns, "the checklist under the old agent was not removed: "+err.Error())
			}
		}
	}

	// Visual children must move before PassOwners rewrites their opening
	// records, because claudeChildOfSession identifies children by src.conv.
	if newName != "" && newName != src.name {
		if e.codex != nil {
			for _, child := range e.codex.Children(src.name) {
				if err := child.Link.SetParent(child.ID, newName); err != nil {
					warns = append(warns, fmt.Sprintf("child %s stays under %s: %v", child.Name, src.name, err))
				}
			}
		}
		warns = append(warns, e.moveClaudeChildrenOf(src.conv, src.name, newName)...)
		warns = append(warns, moveAgyChildren(ctx, src.name, newName)...)
		warns = append(warns, moveAgyTmuxChildren(src.name, newName)...)
	}
	ownership, passErr := stream.PassOwners(src.conv, stream.SessionOwner{Name: newName, Conversation: newConv})
	if passErr != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+passErr.Error())
	}

	detail := fmt.Sprintf("converted %s (%s) to %s (%s): %s; %s", src.name, src.agent, newName, targetAgent, closedDetail, openDetail)
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, newName, ownership, nil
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
			agent:   schema.AgentCodex,
			name:    thread.Name,
			conv:    thread.ID,
			place:   codexPlace(thread),
			parent:  parent,
			owner:   stream.OwnerOf(thread.ID),
			isCodex: true,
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
			agent:  schema.AgentAgy,
			name:   held.Name,
			conv:   held.SessionID,
			place:  agyPlace(held),
			parent: parent,
			owner:  stream.OwnerOf(held.SessionID),
			closeFunc: func(ctx context.Context) (string, error) {
				if agyFrozen(held) {
					if _, err := e.agySleep(ctx, held, held.SessionID, false); err != nil {
						return "", err
					}
				}
				if _, err := agyAsk(ctx, held, agy.Request{Op: agy.OpClose}); err != nil {
					return "", err
				}
				if err := e.waitAgyGone(ctx, held.Holder, held.PID); err != nil {
					return "", err
				}
				return fmt.Sprintf("session %s closed gracefully", held.Name), nil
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
		owner := openerOf(ts.PID)
		if owner.Conversation == "" && ts.SessionID != "" {
			owner = stream.OwnerOf(ts.SessionID)
		}
		conv := ts.SessionID
		if conv == "" {
			conv = req.Conversation
		}
		tmuxSess := *ts
		return convertSource{
			agent:  schema.AgentAgy,
			name:   tmuxSess.Name,
			conv:   conv,
			place:  tmuxSess.place(),
			parent: parent,
			owner:  owner,
			closeFunc: func(ctx context.Context) (string, error) {
				return e.closeAgyTmux(ctx, tmuxSess)
			},
		}, nil
	}

	if targetAgent == schema.AgentClaude {
		return convertSource{}, fmt.Errorf("session %s already runs %s", req.Target, schema.AgentClaude)
	}
	proc, err := lookupAgent(req.Target)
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
	return convertSource{
		agent:  schema.AgentClaude,
		name:   s.Name,
		conv:   s.SessionID,
		place:  place,
		parent: keptParent(proc.Agent, reqParent),
		owner:  openerOf(proc.Agent),
		closeFunc: func(ctx context.Context) (string, error) {
			if onStream(s) {
				if streamFrozen(s) {
					if _, err := e.sessionSleep(ctx, s.Name, s.SessionID, false); err != nil {
						return "", err
					}
				}
				if !req.Anyway {
					return e.closeGently(ctx, s, proc, true)
				}
			}
			return e.closeAgent(ctx, proc)
		},
	}, nil
}

func (e *Executor) moveClaudeChildrenOf(oldConv, oldName, to string) []string {
	sessions, err := allLiveSessions()
	if err != nil {
		return []string{"Claude children were not read: " + err.Error()}
	}
	var warns []string
	for _, s := range sessions {
		if !claudeChildOfSession(s.PID, oldConv, oldName) {
			continue
		}
		if _, err := e.sessionParent(s.Name, to); err != nil {
			warns = append(warns, fmt.Sprintf("Claude child %s stays under %s: %v", s.Name, oldName, err))
		}
	}
	return warns
}

func claudeChildOfSession(pid int, oldConv, oldName string) bool {
	key, err := processOwnerKey(pid)
	if err != nil {
		return false
	}
	opened := ""
	if oldConv != "" && stream.OwnerOf(key).Conversation == oldConv {
		opened = oldName
	}
	return keptParent(pid, opened) == oldName
}

func moveAgyTmuxChildren(from, to string) []string {
	if from == "" || to == "" || from == to {
		return nil
	}
	var warns []string
	for _, ts := range allAgyTmuxSessions() {
		if ts.Parent != from {
			continue
		}
		if _, err := agyTmuxParent(ts, to); err != nil {
			warns = append(warns, fmt.Sprintf("Gemini tmux child %s stays under %s: %v", ts.Name, from, err))
		}
	}
	return warns
}
