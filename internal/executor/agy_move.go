package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

// Move relocates a live Gemini (agy) ACP session to another directory of the
// same mapped project via ACP session/fork. It opens the forked holder first
// (open-before-close), transfers opening records, children, role and checklist,
// and closes the old holder only once the replacement is live. On self-move,
// an in-flight turn finishes cleanly via OpClose{AfterTurn: true} instead of
// being aborted; on a parent's child-move, an in-flight turn is refused.
func (e *Executor) Move(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	if req.Kind != action.SessionMove {
		return "", "", nil, fmt.Errorf("Move handles only %s, not %s", action.SessionMove, req.Kind)
	}
	if th, err := e.codexSession(req.Target); err != nil {
		return "", "", nil, err
	} else if th != nil {
		return "", "", nil, fmt.Errorf("%s is a codex session: only Gemini (agy) sessions on the ACP holder can be moved to another directory", th.Name)
	}
	if req.Project == nil {
		return "", "", nil, fmt.Errorf("session %s move needs its target mapped project", req.Target)
	}
	if !e.restarting.take(req.Target) {
		return "", "", nil, fmt.Errorf("session %s is being restarted, converted or moved already", req.Target)
	}
	defer e.restarting.give(req.Target)
	defer markRestarting(req.Target)()

	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()

	if req.Caller != "" {
		childConv, err := e.checkChild(req.Target, req.Caller)
		if err != nil {
			return "", "", nil, err
		}
		if req.Conversation != "" && req.Conversation != childConv {
			return "", "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a move replaces only the conversation it names",
				req.Target, childConv, req.Conversation)
		}
		req.Conversation = childConv
	}

	if err := served(schema.AgentAgy); err != nil {
		return "", "", nil, err
	}

	sum, err := e.agySession(req.Target)
	if err != nil {
		return "", "", nil, err
	}
	if sum == nil {
		if ts, terr := e.agyTmuxSession(req.Target); terr != nil {
			return "", "", nil, terr
		} else if ts != nil {
			return "", "", nil, fmt.Errorf("session %s runs Gemini in tmux: moving to another directory requires the ACP holder", ts.Name)
		}
		if claude, _, cerr := liveSessionsByName(req.Target); cerr == nil && len(claude) > 0 {
			return "", "", nil, fmt.Errorf("session %s runs Claude Code: use EnterWorktree to move a Claude session to another worktree instead of session_move", req.Target)
		}
		return "", "", nil, fmt.Errorf("no live Gemini session named %s", req.Target)
	}
	if req.Conversation != "" && req.Conversation != sum.SessionID {
		return "", "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a move replaces only the conversation it names",
			sum.Name, sum.SessionID, req.Conversation)
	}

	p, err := chooseProject(req.Target, req.Project)
	if err != nil {
		return "", "", nil, err
	}
	if err := historymove.Pending(registry.ConfigDirs(), p.Path); err != nil {
		return "", "", nil, err
	}
	if sameResolvedDir(p.Path, sum.CWD) {
		return "", "", nil, fmt.Errorf("session %s is already working in %s: name a different directory in the same project", sum.Name, sum.CWD)
	}

	if agyFrozen(*sum) {
		if _, err := e.agySleep(ctx, *sum, sum.SessionID, false); err != nil {
			return "", "", nil, err
		}
	}

	st, err := agyState(ctx, *sum)
	if err != nil {
		return "", "", nil, err
	}
	if st.Ask != nil {
		return "", "", nil, fmt.Errorf("session %s is waiting on a question: answer or dismiss it before moving", sum.Name)
	}
	if len(st.Pending) > 0 {
		return "", "", nil, fmt.Errorf("session %s is waiting on a permission prompt: decide it before moving", sum.Name)
	}
	if req.Caller != "" && st.Busy {
		return "", "", nil, fmt.Errorf("session %s is in the middle of a turn: wait for the turn to finish before moving it", sum.Name)
	}
	if req.Caller == "" && strings.TrimSpace(req.Text) == "" {
		return "", "", nil, fmt.Errorf("moving session %s needs a continuation message (intent)", sum.Name)
	}

	var prevSpec launcher.Spec
	if len(st.Launched) > 0 {
		_ = json.Unmarshal(st.Launched, &prevSpec)
	}

	agyParams, agyWarns := launcher.ParseAgy(p.Launch)
	if prevSpec.Agy != nil && prevSpec.Agy.PanelTools != nil {
		agyParams.PanelTools = prevSpec.Agy.PanelTools
	}
	agyParams.Transport = launcher.TransportStream
	agyParams.RemoteControl = nil
	if st.Model != "" {
		agyParams.Model = st.Model
	}
	if st.Effort != "" {
		agyParams.Effort = st.Effort
	}
	if st.Mode != "" {
		agyParams.PermissionMode = st.Mode
	}
	agyParams.Intent = req.Text

	home := registry.AgyHome{Dir: sum.AgyHome, Contour: sum.Contour}
	if p.Account != nil && p.ConfigDir != "" && sameResolvedDir(p.ConfigDir, sum.AgyHome) {
		home.Account = p.Account.Name
		if home.Contour == "" {
			home.Contour = p.Account.Contour
		}
	}
	if home.Dir == "" {
		resolved, rerr := resolveAgyHome(p)
		if rerr != nil {
			return "", "", nil, rerr
		}
		home = resolved
	}

	oldPlace := agyPlace(*sum)
	oldRole := role.Read(role.Dir(), oldPlace, sum.Name)
	oldChecklist := checklist.Read(checklist.Dir(), oldPlace, sum.Name)
	oldChecklistBinding := mcp.Binding{Place: oldPlace, Name: sum.Name, SessionID: sum.SessionID, Agy: true}

	owner := stream.OwnerOf(sum.SessionID)
	parent := sum.Parent
	if parent == "" {
		parent = p.Parent
	}
	if parent == "" && owner.Name != "" {
		parent = owner.Name
	}

	p.Session = sum.Name
	p.RC = ""
	p.Parent = parent
	p.ReplaceConversation = sum.SessionID
	p.ReplaceTmux = ""
	p.Codex = nil

	// Role and checklist keys follow the common git dir (so worktrees of one
	// repo share the same key). For non-git dirs within a mapped project,
	// pre-write the role before launching and restore on failure, as Convert does.
	expectedPlace := mcp.Place{ConfigDir: home.Dir, Dir: p.Path}
	var prevTargetRole *role.Role
	preWroteRole := false
	if oldRole != nil && role.File(expectedPlace, sum.Name) != role.File(oldPlace, sum.Name) {
		prevTargetRole = role.Read(role.Dir(), expectedPlace, sum.Name)
		if err := role.WriteCopy(role.Dir(), oldRole, expectedPlace, sum.Name); err == nil {
			preWroteRole = true
		}
	}
	restorePreWrittenRole := func() error {
		if !preWroteRole {
			return nil
		}
		if prevTargetRole != nil {
			return role.WriteCopy(role.Dir(), prevTargetRole, expectedPlace, sum.Name)
		}
		return role.Remove(role.Dir(), expectedPlace, sum.Name)
	}

	openDetail, rep, newCfgDir, openErr := e.openAgy(ctx, p, agyParams, agyWarns, owner, "", true, agyStartOpts{
		resume:       sum.SessionID,
		fork:         true,
		switchedFrom: sum.SessionID,
		home:         &home,
	})
	var warns []string
	newName, newConv, newPID := rep.Session, rep.Conversation, rep.Agent
	live := openErr == nil && newConv != "" && newConv != sum.SessionID
	if !live && openErr != nil && newName != "" && newConv != "" && newConv != sum.SessionID {
		live = true
		warns = append(warns, openErr.Error())
	}
	if !live {
		if openErr == nil {
			openErr = fmt.Errorf("fork did not return a new conversation id (got %q)", newConv)
		}
		if err := restorePreWrittenRole(); err != nil {
			openErr = fmt.Errorf("%w; existing target role could not be restored: %v", openErr, err)
		}
		return "", "", nil, fmt.Errorf("session %s stays in %s: the moved session did not start in %s: %w",
			sum.Name, sum.CWD, p.Path, openErr)
	}

	// Mark the old conversation superseded immediately so name-addressed calls
	// resolve to the moved holder while the old holder finishes its turn or closes.
	if err := markSupersededProcess(sum.SessionID, agyPID(*sum)); err != nil {
		warns = append(warns, "the outgoing session could not be marked superseded: "+err.Error())
	}

	newPlace := mcp.Place{ConfigDir: newCfgDir, Dir: p.Path}
	if oldRole != nil && role.File(oldPlace, sum.Name) != role.File(newPlace, newName) {
		if !preWroteRole || newName != sum.Name || role.File(newPlace, newName) != role.File(expectedPlace, sum.Name) {
			if err := role.WriteCopy(role.Dir(), oldRole, newPlace, newName); err != nil {
				warns = append(warns, "the role was not carried over: "+err.Error())
			}
			if preWroteRole && role.File(expectedPlace, sum.Name) != role.File(newPlace, newName) {
				if err := restorePreWrittenRole(); err != nil {
					warns = append(warns, "the previous role under "+sum.Name+" was not restored: "+err.Error())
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
			Agy:       true,
		}
		if checklist.FileFor(oldChecklistBinding) != checklist.FileFor(dstChecklistBinding) {
			if _, err := checklist.Copy(checklist.Dir(), oldChecklist, dstChecklistBinding); err != nil {
				warns = append(warns, "the checklist was not carried over: "+err.Error())
			}
		}
	}

	if newName != "" && newName != sum.Name {
		warns = append(warns, e.moveChildren(ctx, sum.SessionID, sum.Name, newName)...)
	}
	ownership, passErr := stream.PassOwners(sum.SessionID, stream.SessionOwner{Name: newName, Conversation: newConv})
	if passErr != nil {
		warns = append(warns, "the children's opening records were not all transferred: "+passErr.Error())
	}

	// Remove the old opening record before closing the old holder so an
	// AfterTurn self-move cannot spool a stale interrupted report to the parent
	// and crew_status / checkChild immediately see only the moved holder.
	if owner.Conversation != "" && stream.OwnerOf(newConv).Conversation == owner.Conversation {
		if err := os.Remove(stream.OpenedPath(sum.SessionID)); err != nil && !os.IsNotExist(err) {
			warns = append(warns, "the opening record under the old conversation was not removed: "+err.Error())
		}
	}

	var closedDetail string
	var closeErr error
	if req.Caller == "" && st.Busy {
		if _, err := agyAsk(ctx, *sum, agy.Request{Op: agy.OpClose, AfterTurn: true}); err != nil {
			if !procExists(sum.Holder) && !procExists(sum.PID) {
				clearSuperseded(sum.SessionID)
				closedDetail = fmt.Sprintf("old session %s already exited", sum.Name)
			} else {
				killDetail, killErr := e.agyKill(ctx, *sum)
				if killErr == nil {
					closedDetail = killDetail
					warns = append(warns, fmt.Sprintf("after-turn close of %s failed (%v); escalated to kill", sum.Name, err))
				} else {
					closeErr = fmt.Errorf("after-turn close failed (%w); kill escalation also failed (%v)", err, killErr)
				}
			}
		} else {
			closedDetail = fmt.Sprintf("old session %s closes at the end of this turn", sum.Name)
		}
	} else {
		closedDetail, closeErr = e.agyClose(ctx, *sum, sum.SessionID, false, "move")
		if closeErr != nil {
			gentleErr := closeErr
			killDetail, killErr := e.agyKill(ctx, *sum)
			if killErr == nil {
				closedDetail, closeErr = killDetail, nil
				warns = append(warns, fmt.Sprintf("gentle close of %s failed (%v); escalated to kill", sum.Name, gentleErr))
			} else {
				closeErr = fmt.Errorf("close failed (%w); kill escalation also failed (%v)", gentleErr, killErr)
			}
		}
		if closeErr == nil {
			clearSuperseded(sum.SessionID)
		}
	}
	if closeErr != nil {
		return "", newName, ownership, fmt.Errorf("moved session %s started in %s, but old session %s could not be closed: %w",
			newName, p.Path, sum.Name, closeErr)
	}

	if oldRole != nil && role.File(oldPlace, sum.Name) != role.File(newPlace, newName) {
		if err := role.Remove(role.Dir(), oldPlace, sum.Name); err != nil {
			warns = append(warns, "the role under the old directory was not removed: "+err.Error())
		}
	}
	if oldChecklist != nil && checklist.FileFor(oldChecklistBinding) != checklist.FileFor(dstChecklistBinding) {
		if err := checklist.Remove(checklist.Dir(), oldChecklistBinding); err != nil {
			warns = append(warns, "the checklist under the old directory was not removed: "+err.Error())
		}
	}

	detail := fmt.Sprintf("moved %s from %s to %s (%s -> %s): %s; %s",
		newName, sum.CWD, p.Path, sum.SessionID, newConv, openDetail, closedDetail)
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, newName, ownership, nil
}

func sameResolvedDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		ra = filepath.Clean(a)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		rb = filepath.Clean(b)
	}
	return ra == rb
}
