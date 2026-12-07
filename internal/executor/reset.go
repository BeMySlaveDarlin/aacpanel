package executor

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/launcher"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
	"aacpanel/internal/toolset"
)

var tmuxResetWait = 20 * time.Second

// reset clears a live session's context in place without restarting its
// process: Claude runs /clear, Codex opens a fresh thread on the same daemon
// and unloads the old one, and Gemini switches to a fresh ACP session inside
// the same holder.
func (e *Executor) reset(ctx context.Context, req action.Request) (string, *action.OwnerTransfer, error) {
	thread, err := e.codexSession(req.Target)
	if err != nil {
		return "", nil, err
	}
	if thread != nil {
		return e.codexReset(ctx, *thread, req)
	}
	if sum, err := e.agySession(req.Target); err != nil {
		return "", nil, err
	} else if sum != nil {
		return e.agyReset(ctx, *sum, req)
	}
	if ts, err := e.agyTmuxSession(req.Target); err != nil {
		return "", nil, err
	} else if ts != nil {
		return "", nil, fmt.Errorf("session %s runs Gemini in tmux: move it to the stream or restart it to reset its context", ts.Name)
	}
	if !e.restarting.take(req.Target) {
		return "", nil, fmt.Errorf("session %s is being reset or restarted already", req.Target)
	}
	defer e.restarting.give(req.Target)
	s, err := findOneLiveSession(req.Target)
	if err != nil {
		return "", nil, err
	}
	if req.Conversation != "" && s.SessionID != req.Conversation {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a reset clears only the conversation it names",
			s.Name, s.SessionID, req.Conversation)
	}
	if onStream(s) {
		return e.streamReset(ctx, s, req.Text, req.Anyway)
	}
	return e.tmuxReset(ctx, s, req.Text, req.Anyway)
}

func (e *Executor) clearCommand(ctx context.Context, req action.Request) (string, *action.OwnerTransfer, error) {
	if th, err := e.codexSession(req.Target); err != nil {
		return "", nil, err
	} else if th != nil {
		detail, err := e.codexAction(ctx, *th, req)
		return detail, nil, err
	}
	if sum, err := e.agySession(req.Target); err != nil {
		return "", nil, err
	} else if sum != nil {
		detail, err := e.agyAction(ctx, *sum, req)
		return detail, nil, err
	}
	if ts, err := e.agyTmuxSession(req.Target); err != nil {
		return "", nil, err
	} else if ts != nil {
		detail, err := e.agyTmuxAction(ctx, *ts, req)
		return detail, nil, err
	}
	s, err := findOneLiveSession(req.Target)
	if err != nil {
		return "", nil, err
	}
	if onStream(s) {
		if !e.restarting.take(req.Target) {
			return "", nil, fmt.Errorf("session %s is being reset or restarted already", req.Target)
		}
		defer e.restarting.give(req.Target)
		return e.streamReset(ctx, s, "", false)
	}
	detail, err := e.sessionCommand(ctx, req.Target, req.Command)
	return detail, nil, err
}

func (e *Executor) streamReset(ctx context.Context, s liveSession, intent string, force bool) (string, *action.OwnerTransfer, error) {
	if sum, ok := stream.Held(s.SessionID, s.PID); ok && sum.Protocol < stream.ResetSince {
		return "", nil, fmt.Errorf("session %s runs on an older stream holder (protocol %d); restart the session once to enable context reset", s.Name, sum.Protocol)
	}
	if streamFrozen(s) {
		if _, err := e.sessionSleep(ctx, s.Name, s.SessionID, false); err != nil {
			return "", nil, err
		}
	}
	reply, err := streamAsk(ctx, s, stream.Request{Op: stream.OpReset, Text: intent, Force: force})
	if err != nil {
		return "", nil, err
	}
	newID := reply.SessionID
	if newID == "" || newID == s.SessionID {
		return "", nil, fmt.Errorf("session %s did not switch to a new conversation id after /clear", s.Name)
	}
	var warns []string
	if reply.Warning != "" {
		warns = append(warns, reply.Warning)
	}
	if key, err := processOwnerKey(s.PID); err == nil {
		if err := stream.KeepOpenedConversation(key, newID); err != nil {
			warns = append(warns, "the session's opening record kept its previous conversation: "+err.Error())
		}
	}
	ownership, err := stream.PassOwners(s.SessionID, stream.SessionOwner{Name: s.Name, Conversation: newID})
	if err != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+err.Error())
	}
	if ownership == nil {
		ownership = &action.OwnerTransfer{From: s.SessionID, Name: s.Name, Conversation: newID}
	}
	detail := fmt.Sprintf("session %s context reset on the stream (conversation %s)", s.Name, newID)
	if strings.TrimSpace(intent) != "" && reply.Warning == "" {
		detail += "; opening message: " + shortIntent(intent)
	}
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

func (e *Executor) tmuxReset(ctx context.Context, s liveSession, intent string, force bool) (string, *action.OwnerTransfer, error) {
	t, kerr := termFor(ctx, s.PID)
	if kerr != nil {
		return "", nil, fmt.Errorf("session %s cannot reset its context in tmux: %w", s.Name, kerr)
	}
	if force && s.Status == "busy" {
		if err := t.send(ctx, escKey); err != nil {
			return "", nil, fmt.Errorf("session %s did not accept Esc before /clear: %w", s.Name, err)
		}
		_, _ = composerFree(ctx, t)
	}
	oldID := s.SessionID
	if _, err := pasteAndSendWith(ctx, t, typed(&action.Command{Name: "clear"}), watchTranscript(s), nil); err != nil {
		return "", nil, fmt.Errorf("session %s did not accept /clear: %w", s.Name, err)
	}
	cur, err := e.waitTmuxConversation(ctx, s.PID, oldID)
	if err != nil {
		return "", nil, fmt.Errorf("session %s did not switch to a new conversation after /clear: %w", s.Name, err)
	}
	// If the terminal screen is readable, wait briefly for the composer to
	// settle after /clear before typing the fresh context's intent.
	if _, seen := t.screen(ctx); seen {
		_, _ = composerFree(ctx, t)
	}
	var warns []string
	if strings.TrimSpace(intent) != "" {
		if _, err := typeText(ctx, cur, t, intent); err != nil {
			warns = append(warns, "the opening message was not typed: "+err.Error())
		}
	}
	if key, err := processOwnerKey(cur.PID); err == nil {
		if err := stream.KeepOpenedConversation(key, cur.SessionID); err != nil {
			warns = append(warns, "the session's opening record kept its previous conversation: "+err.Error())
		}
	}
	ownership, err := stream.PassOwners(oldID, stream.SessionOwner{Name: cur.Name, Conversation: cur.SessionID})
	if err != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+err.Error())
	}
	if ownership == nil {
		ownership = &action.OwnerTransfer{From: oldID, Name: cur.Name, Conversation: cur.SessionID}
	}
	detail := fmt.Sprintf("session %s context reset in tmux (conversation %s)", cur.Name, cur.SessionID)
	if strings.TrimSpace(intent) != "" && len(warns) == 0 {
		detail += "; opening message: " + shortIntent(intent)
	}
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

func (e *Executor) waitTmuxConversation(ctx context.Context, pid int, oldID string) (liveSession, error) {
	deadline := time.Now().Add(tmuxResetWait)
	for {
		if cur, ok := liveSessionByPID(pid); ok && cur.SessionID != "" && cur.SessionID != oldID {
			return cur, nil
		}
		if !procExists(pid) {
			return liveSession{}, fmt.Errorf("process %d exited", pid)
		}
		if !time.Now().Before(deadline) {
			return liveSession{}, fmt.Errorf("conversation stayed %s after %s", oldID, tmuxResetWait)
		}
		select {
		case <-ctx.Done():
			return liveSession{}, ctx.Err()
		case <-time.After(e.pollEvery()):
		}
	}
}

func liveSessionByPID(pid int) (liveSession, bool) {
	all, err := allLiveSessions()
	if err != nil {
		return liveSession{}, false
	}
	for _, s := range all {
		if s.PID == pid {
			return s, true
		}
	}
	return liveSession{}, false
}

func (e *Executor) codexReset(ctx context.Context, th codex.Thread, req action.Request) (string, *action.OwnerTransfer, error) {
	if req.Conversation != "" && req.Conversation != th.ID {
		return "", nil, fmt.Errorf("session %s runs thread %s, not %s: a reset replaces only the thread it names",
			th.Name, th.ID, req.Conversation)
	}
	if !e.restarting.take(th.Name) {
		return "", nil, fmt.Errorf("session %s is being reset or restarted already", th.Name)
	}
	defer e.restarting.give(th.Name)
	if th.Link.Closing(th.ID) {
		return "", nil, fmt.Errorf("session %s has a replacement already and closes after this turn", th.Name)
	}
	terminals, err := codexTerminals(ctx, []string{th.ID})
	if err != nil {
		return "", nil, fmt.Errorf("the terminal of session %s was not checked: %w", th.Name, err)
	}
	if terminals[th.ID] != "" {
		return "", nil, fmt.Errorf("session %s runs in tmux: reset from the Codex terminal", th.Name)
	}
	begin, err := th.Link.RestartSettings(th.ID)
	if err != nil {
		return "", nil, err
	}
	begin.Owner = stream.OwnerOf(th.ID)
	var warns []string
	var mapIntent string
	panelToolsOn := true
	if req.Project != nil {
		c, pwarns := launcher.ParseCodex(req.Project.Launch)
		warns = append(warns, pwarns...)
		sandbox, approval, reviewer, plan, permWarn := c.Permissions()
		if permWarn != "" {
			warns = append(warns, permWarn)
		}
		if begin.Model == "" {
			begin.Model = c.Model
		}
		if begin.Effort == "" {
			begin.Effort = c.Effort
		}
		if begin.Sandbox == "" {
			begin.Sandbox = sandbox
		}
		if begin.Approval == "" {
			begin.Approval = approval
		}
		if begin.Reviewer == "" {
			begin.Reviewer = reviewer
		}
		if !begin.Plan {
			begin.Plan = plan
		}
		begin.Workspace = begin.Sandbox == "workspace-write" && req.Project.Codex != nil
		if req.Project.Codex != nil {
			if err := req.Project.Codex.Validate(); err != nil {
				return "", nil, err
			}
			begin.WritableRoots = req.Project.Codex.WritableRoots
		}
		mapIntent = c.Intent
		if c.PanelTools != nil && !*c.PanelTools {
			panelToolsOn = false
		}
	}
	warns = append(warns, prepareCodexLaunch(ctx, th.Link, &begin)...)
	switch {
	case req.Text != "":
		begin.Message = req.Text
	case req.Clean:
		begin.Message = ""
	default:
		values, err := sessionintent.Read(sessionintent.Dir(), codexPlace(th), th.Name)
		if err != nil {
			return "", nil, fmt.Errorf("the messages of session %s were not read: %w", th.Name, err)
		}
		begin.Message = values.Pick(sessionintent.Restart, mapIntent)
	}
	if begin.Name == "" {
		begin.Name = th.Name
	}
	if panelToolsOn {
		if path, err := toolServer(); err == nil {
			begin.Tools, begin.Allowed = path, toolset.CodexAllowedFor(begin.CWD)
		} else {
			warns = append(warns, "the replacement starts without the panel's tools: "+err.Error())
		}
	}
	id, err := th.Link.Start(ctx, begin)
	if err != nil {
		if id != "" {
			if _, closeErr := th.Link.Close(ctx, id); closeErr != nil {
				return "", nil, fmt.Errorf("session %s stays open: %w; incomplete replacement %s could not be closed: %v",
					th.Name, err, codex.SessionName(id), closeErr)
			}
		}
		return "", nil, fmt.Errorf("session %s stays open: its replacement thread did not start: %w", th.Name, err)
	}
	name := codex.SessionName(id)
	if err := role.Move(role.Dir(), codexPlace(th), th.Name, name); err != nil {
		warns = append(warns, "the role stayed under the old name: "+err.Error())
	}
	if err := sessionintent.Move(sessionintent.Dir(), codexPlace(th), th.Name, name); err != nil {
		warns = append(warns, "the messages stayed under the old name: "+err.Error())
	}
	if err := checklist.MoveThread(checklist.Dir(), th.ID, id); err != nil {
		warns = append(warns, "the checklist stayed under the old thread: "+err.Error())
	}
	for _, child := range e.codex.Children(th.Name) {
		if err := child.Link.SetParent(child.ID, name); err != nil {
			warns = append(warns, fmt.Sprintf("child %s stays under %s: %v", child.Name, th.Name, err))
		}
	}
	warns = append(warns, e.moveClaudeChildren(th, name)...)
	warns = append(warns, moveAgyChildren(ctx, th.Name, name)...)
	ownership, err := stream.PassOwners(th.ID, stream.SessionOwner{Name: name, Conversation: id})
	if err != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+err.Error())
	}
	if ownership == nil {
		ownership = &action.OwnerTransfer{From: th.ID, Name: name, Conversation: id}
	}
	detail := fmt.Sprintf("session %s context reset to %s in %s; the old thread was unloaded", th.Name, name, begin.CWD)
	if _, err := th.Link.Close(ctx, th.ID); err != nil {
		detail = fmt.Sprintf("session %s context reset to %s in %s", th.Name, name, begin.CWD)
		warns = append(warns, fmt.Sprintf("old thread %s could not be unloaded: %v", th.Name, err))
	}
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

func (e *Executor) agyReset(ctx context.Context, sum agy.Summary, req action.Request) (string, *action.OwnerTransfer, error) {
	if req.Conversation != "" && req.Conversation != sum.SessionID {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a reset clears only the conversation it names",
			sum.Name, sum.SessionID, req.Conversation)
	}
	if sum.Protocol < agy.ResetSince {
		return "", nil, fmt.Errorf("session %s runs on an older Gemini holder (protocol %d); restart the session once to enable context reset", sum.Name, sum.Protocol)
	}
	if !e.restarting.take(sum.Name) {
		return "", nil, fmt.Errorf("session %s is being reset or restarted already", sum.Name)
	}
	defer e.restarting.give(sum.Name)

	if agyFrozen(sum) {
		if _, err := e.agySleep(ctx, sum, sum.SessionID, false); err != nil {
			return "", nil, err
		}
	}
	reply, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpReset, Text: req.Text, Force: req.Anyway})
	if err != nil {
		return "", nil, err
	}
	newID := reply.SessionID
	if newID == "" || newID == sum.SessionID {
		return "", nil, fmt.Errorf("session %s did not switch to a new ACP session", sum.Name)
	}
	var warns []string
	if reply.Warning != "" {
		warns = append(warns, reply.Warning)
	}
	if opened := stream.OpenedOf(sum.SessionID); opened.Conversation != "" {
		moved := stream.OpenedSession{
			SessionOwner: opened.SessionOwner,
			Session:      sum.Name,
			SessionID:    newID,
			Agent:        agy.Agent,
			Profile:      opened.Profile,
		}
		if err := stream.KeepOpened(newID, moved); err != nil {
			warns = append(warns, "the session's opening record stayed under its previous conversation: "+err.Error())
		} else {
			_ = os.Remove(stream.OpenedPath(sum.SessionID))
		}
	}
	ownership, err := stream.PassOwners(sum.SessionID, stream.SessionOwner{Name: sum.Name, Conversation: newID})
	if err != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+err.Error())
	}
	if ownership == nil {
		ownership = &action.OwnerTransfer{From: sum.SessionID, Name: sum.Name, Conversation: newID}
	}
	detail := fmt.Sprintf("session %s context reset in agy (conversation %s)", sum.Name, newID)
	if strings.TrimSpace(req.Text) != "" && reply.Warning == "" {
		detail += "; opening message: " + shortIntent(req.Text)
	}
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}
