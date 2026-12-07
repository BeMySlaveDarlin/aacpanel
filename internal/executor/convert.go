package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"aacpanel/internal/action"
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

type convertSource struct {
	agent     string
	name      string
	conv      string
	tmuxName  string
	place     mcp.Place
	parent    string
	owner     stream.SessionOwner
	isCodex   bool
	closeFunc func(context.Context) (string, error)
}

// Convert opens the target agent on a stream/daemon transport first, carries
// over the session's name, parent, opener, role, checklist and children across
// agent config dirs, and closes the old session only once the replacement is
// live so a failed open never leaves zero sessions.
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
		openDetail, newName, newConv, newCfgDir, link, openErr = e.openCodex(ctx, p, codexParams, codexWarns, src.owner, true)
		if openErr == nil {
			live = true
		} else if newConv != "" && link != nil {
			if link.Held(newConv) {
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
	if closeErr != nil {
		closedDetail = fmt.Sprintf("old session %s stays open", src.name)
		warns = append(warns, fmt.Sprintf("the old session %s could not be closed: %v", src.name, closeErr))
	} else {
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
	}

	detail := fmt.Sprintf("converted %s (%s) to %s (%s): %s; %s", src.name, src.agent, newName, targetAgent, openDetail, closedDetail)
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, newName, ownership, nil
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
				return e.agyClose(ctx, held, held.SessionID, false, "convert")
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
			agent:    schema.AgentAgy,
			name:     tmuxSess.Name,
			conv:     conv,
			tmuxName: tmuxSess.Name,
			place:    tmuxSess.place(),
			parent:   parent,
			owner:    owner,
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
	tmuxName := ""
	if !onStream(s) {
		tmuxName = s.Name
	}
	return convertSource{
		agent:    schema.AgentClaude,
		name:     s.Name,
		conv:     s.SessionID,
		tmuxName: tmuxName,
		place:    place,
		parent:   keptParent(proc.Agent, reqParent),
		owner:    openerOf(proc.Agent),
		closeFunc: func(ctx context.Context) (string, error) {
			return e.closeClaudeSession(ctx, s, proc, !req.Anyway)
		},
	}, nil
}
