package executor

import (
	"context"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/launcher"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
	"aacpanel/internal/toolset"
)

func (e *Executor) codexRestart(ctx context.Context, th codex.Thread, req action.Request) (string, *action.OwnerTransfer, error) {
	if req.Conversation != "" && req.Conversation != th.ID {
		return "", nil, fmt.Errorf("session %s runs thread %s, not %s: a restart replaces only the thread it names", th.Name, th.ID, req.Conversation)
	}

	if req.Resume != "" && req.Resume != th.ID {
		return "", nil, fmt.Errorf("session %s runs thread %s, not %s: a restart resumes only its own thread", th.Name, th.ID, req.Resume)
	}
	if !e.restarting.take(th.Name) {
		return "", nil, fmt.Errorf("session %s is being restarted already", th.Name)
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
		return "", nil, fmt.Errorf("session %s runs in tmux: restart from the Codex terminal", th.Name)
	}
	if req.Resume != "" {
		wasBusy, err := th.Link.Restart(ctx, th.ID)
		if err != nil {
			return "", nil, err
		}
		// The session's words for the conversation it goes on with come in the
		// panel's envelope, as claude's do.
		text := launcher.OpeningMessage(restartIntentKey(req.Text), req.Text)
		if text == "" && wasBusy {
			text = restartContinuation(activeThreadChecklistStep(th.ID), nil)
		}
		if text != "" {
			if _, err := th.Link.Send(ctx, th.ID, codex.Message{Text: text}); err != nil {
				return "", nil, fmt.Errorf("session %s reloaded, but did not take its continuation message: %w", th.Name, err)
			}
		}
		return fmt.Sprintf("session %s reloaded the same thread %s; the running turn and background terminals ended", th.Name, th.ID), nil, nil
	}
	if req.Project == nil {
		return "", nil, fmt.Errorf("session %s has no project on the map to restart from", th.Name)
	}
	begin, err := th.Link.RestartSettings(th.ID)
	if err != nil {
		return "", nil, err
	}
	c, warns := launcher.ParseCodex(req.Project.Launch)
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
	begin.Owner = stream.OwnerOf(th.ID)
	if begin.Approval == "" {
		begin.Approval = approval
	}
	if begin.Reviewer == "" {
		begin.Reviewer = reviewer
	}
	if !begin.Plan {
		begin.Plan = plan
	}
	// A helper's workspace follows the sandbox prepareCodexLaunch settles.
	begin.Workspace = begin.Sandbox == "workspace-write" && req.Project.Codex != nil
	if req.Project.Codex != nil {
		if err := req.Project.Codex.Validate(); err != nil {
			return "", nil, err
		}
		begin.WritableRoots = req.Project.Codex.WritableRoots
	}
	warns = append(warns, prepareCodexLaunch(ctx, th.Link, &begin)...)
	// The link keeps no writable roots of a thread's start, so roots given
	// only to the replaced thread's start do not come along; a sandbox that
	// writes nothing or everything has no roots to lose.
	if begin.Sandbox != "read-only" && begin.Sandbox != "danger-full-access" {
		warns = append(warns, "writable roots given only to the replaced thread's start are not carried over: the "+
			"replacement has config.toml's, the launch's and the panel's own")
	}
	begin.Message = c.Intent
	if req.Text != "" {
		begin.Message = req.Text
	} else if !req.Clean {
		values, err := sessionintent.Read(sessionintent.Dir(), codexPlace(th), th.Name)
		if err != nil {
			return "", nil, fmt.Errorf("the messages of session %s were not read: %w", th.Name, err)
		}
		begin.Message = values.Pick(sessionintent.Restart, c.Intent)
	}
	if req.Clean {
		begin.Message = ""
	}
	// Signed as the launcher signs claude's and Gemini's first message after a
	// restart: the session's own words, or the saved restart message.
	begin.Message = launcher.OpeningMessage(restartIntentKey(req.Text), begin.Message)
	// Naming materializes a thread with no first message, so it can be
	// resumed and receive follow-ups immediately after this action returns.
	// The replacement goes by the name the panel gave the old thread; one
	// without such a name is named after the old session.
	if begin.Name == "" {
		begin.Name = th.Name
	}
	if c.PanelTools == nil || *c.PanelTools {
		if path, err := toolServer(); err == nil {
			begin.Tools, begin.Allowed = path, toolset.CodexToolsFor(th.Link.Home(), begin.CWD)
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
		return "", nil, fmt.Errorf("session %s stays open: its replacement did not start: %w", th.Name, err)
	}
	name := codex.SessionName(id)
	if err := role.Move(role.Dir(), codexPlace(th), th.Name, name); err != nil {
		warns = append(warns, "the role stayed under the old name: "+err.Error())
	}
	if err := sessionintent.Move(sessionintent.Dir(), codexPlace(th), th.Name, name); err != nil {
		warns = append(warns, "the messages stayed under the old name: "+err.Error())
	}
	warns = append(warns, e.moveChildren(ctx, th.ID, th.Name, name)...)
	ownership, err := stream.PassOwners(th.ID, stream.SessionOwner{Name: name, Conversation: id})
	if err != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+err.Error())
	}
	closing := "the old thread closes after this turn"
	if req.Anyway || (req.Clean && req.Conversation == "") {
		// A forced cycle has spent its grace; a clean restart from the
		// screen interrupts now. A calling tool must receive its reply first.
		if _, err := th.Link.Close(ctx, th.ID); err != nil {
			return "", ownership, fmt.Errorf("replacement %s started, but session %s could not be closed: %w", name, th.Name, err)
		}
		closing = "the old thread was closed"
	} else if err := th.Link.CloseAfterTurn(th.ID); err != nil {
		return "", ownership, fmt.Errorf("replacement %s started, but session %s could not be scheduled to close: %w", name, th.Name, err)
	}
	detail := fmt.Sprintf("session %s replaced by %s in %s; %s", th.Name, name, begin.CWD, closing)
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

// moveChildren updates the visual parent of every live child standing under
// from when its parent's session address changes to to. Must run before
// stream.PassOwners rewrites opening records so claudeChildOf still sees oldConv.
func (e *Executor) moveChildren(ctx context.Context, oldConv, from, to string) []string {
	if from == "" || to == "" || from == to {
		return nil
	}
	var warns []string
	if e.codex != nil {
		for _, child := range e.codex.Children(from) {
			if err := child.Link.SetParent(child.ID, to); err != nil {
				warns = append(warns, fmt.Sprintf("child %s stays under %s: %v", child.Name, from, err))
			}
		}
	}
	warns = append(warns, e.moveClaudeChildren(oldConv, from, to)...)
	warns = append(warns, moveAgyChildren(ctx, from, to)...)
	warns = append(warns, moveAgyTmuxChildren(from, to)...)
	return warns
}

func (e *Executor) moveClaudeChildren(oldConv, oldName, to string) []string {
	sessions, err := allLiveSessions()
	if err != nil {
		return []string{"Claude children were not read: " + err.Error()}
	}
	var warns []string
	for _, s := range sessions {
		if !claudeChildOf(s.PID, oldConv, oldName) {
			continue
		}
		if _, err := e.sessionParent(s.Name, to); err != nil {
			warns = append(warns, fmt.Sprintf("Claude child %s stays under %s: %v", s.Name, oldName, err))
		}
	}
	return warns
}

// claudeChildOf says whether a live claude session stands under oldName. The
// sandbox of the executor does not let it read the environment the session
// was given its parent in, so a child is the session oldConv opened, by
// the opening record of its process, unless it was stood elsewhere since; or
// one stood under oldName later.
func claudeChildOf(pid int, oldConv, oldName string) bool {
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
