package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/launcher"
	"aacpanel/internal/observer"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

func (e *Executor) agyRestart(ctx context.Context, sum agy.Summary, req action.Request) (detail string, ownership *action.OwnerTransfer, err error) {
	if req.Conversation != "" && req.Conversation != sum.SessionID {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a restart replaces only the conversation it names",
			sum.Name, sum.SessionID, req.Conversation)
	}
	if req.Resume != "" && req.Resume != sum.SessionID {
		return "", nil, fmt.Errorf("session %s runs conversation %s, not %s: a restart resumes only its own conversation",
			sum.Name, sum.SessionID, req.Resume)
	}
	if req.Resume != "" && sum.AgyHome != "" {
		if err := agy.CheckRoot(ctx, sum.AgyHome, req.Resume); err != nil {
			return "", nil, err
		}
	}
	if !e.restarting.take(sum.Name) {
		return "", nil, fmt.Errorf("session %s is being restarted already", sum.Name)
	}
	defer e.restarting.give(sum.Name)

	if agyFrozen(sum) {
		if _, err := e.agySleep(ctx, sum, sum.SessionID, false); err != nil {
			return "", nil, err
		}
	}

	st, err := agyState(ctx, sum)
	if err != nil {
		return "", nil, err
	}

	var prevSpec launcher.Spec
	if len(st.Launched) > 0 {
		_ = json.Unmarshal(st.Launched, &prevSpec)
	}

	dir := sum.CWD
	home := sum.AgyHome
	contour := sum.Contour
	parent := sum.Parent
	launch := prevSpec.Launch
	var panelTools *bool
	if prevSpec.Agy != nil {
		panelTools = prevSpec.Agy.PanelTools
	}
	model, effort, mode := st.Model, st.Effort, st.Mode
	var warns []string
	var mapIntent string

	if req.Project != nil {
		next, err := chooseProject(sum.Name, req.Project)
		if err != nil {
			return "", nil, err
		}
		dir = next.Path
		launch = next.Launch
		if parent == "" {
			parent = next.Parent
		}
		if h, ok := agyHomeOf(next); ok {
			home, contour = h.Dir, h.Contour
		}
		parsed, pwarns := launcher.ParseAgy(next.Launch)
		warns = append(warns, pwarns...)
		panelTools = parsed.PanelTools
		mapIntent = parsed.Intent
		if req.Resume == "" {
			if parsed.Model != "" {
				model = parsed.Model
			}
			if parsed.Effort != "" {
				effort = parsed.Effort
			}
			if parsed.PermissionMode != "" {
				if acpMode := parsed.ACPMode(); acpMode != "" {
					mode = acpMode
				}
			}
		}
	}
	if req.Resume != "" && home != "" && home != sum.AgyHome {
		if err := agy.CheckRoot(ctx, home, req.Resume); err != nil {
			return "", nil, err
		}
	}

	var intent, intentKey string
	if req.Resume != "" {
		intent = req.Text
	} else {
		switch {
		case req.Text != "":
			intent = req.Text
		case req.Clean:
			intent = ""
		default:
			intent = mapIntent
			intentKey = sessionintent.Restart
		}
	}

	owner := stream.OwnerOf(sum.SessionID)
	var handoff func(context.Context, bool) error
	if req.Resume != "" {
		if start, ok := procStart(sum.PID); ok {
			handoff, err = e.beginRestartHandoff(observer.Owner{
				Session: sum.Name, Conversation: sum.SessionID, PID: sum.PID, Start: start, Agy: true,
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
	var activeStep string
	var lostWork []string
	if req.Resume != "" && req.Text == "" {
		activeStep = activeChecklistStep(agyPlace(sum), sum.Name)
		lostWork = agyWorkNames(sum.SessionID, sum.PID)
	}
	closeRep, err := agyAsk(ctx, sum, agy.Request{Op: agy.OpClose})
	if err != nil {
		return "", nil, fmt.Errorf("the restart stopped at closing, nothing was started: %w", err)
	}
	if err := e.waitAgyGone(ctx, sum.Holder, sum.PID); err != nil {
		return "", nil, fmt.Errorf("the restart stopped at closing, nothing was started: %w", err)
	}
	if req.Resume != "" && req.Text == "" {
		wasBusy := st.Busy && st.Ask == nil && len(st.Pending) == 0
		if closeRep.WasBusy != nil {
			wasBusy = *closeRep.WasBusy
		}
		if wasBusy {
			intent = restartContinuation(activeStep, lostWork)
		}
	}

	bin, err := launcherPath()
	if err != nil {
		return "", nil, err
	}
	pendingFrom := ""
	if req.Resume == "" {
		pendingFrom = sum.SessionID
	}
	nextSpec := launcher.Spec{
		Dir:       dir,
		Session:   sum.Name,
		Resume:    req.Resume,
		Launch:    launch,
		ConfigDir: home,
		Parent:    parent,
		IntentKey: intentKey,
		Agy: &launcher.AgySpec{
			Home:        home,
			Contour:     contour,
			Model:       model,
			Effort:      effort,
			Mode:        mode,
			Intent:      intent,
			PanelTools:  panelTools,
			PendingFrom: pendingFrom,
		},
	}
	rep, err := e.runInUnit(ctx, bin, launchFlag, "restarting agy session", e.memory.Session, nextSpec)
	if err != nil {
		return "", nil, fmt.Errorf("session %s closed; the new session did not start: %w", sum.Name, err)
	}
	started = true
	if err := keepAgyOwner(rep, contour, owner); err != nil {
		warns = append(warns, err.Error())
	}
	if req.Resume == "" && rep.Conversation != "" && rep.Conversation != sum.SessionID {
		var passErr error
		ownership, passErr = stream.PassOwners(sum.SessionID, stream.SessionOwner{
			Name:         rep.Session,
			Conversation: rep.Conversation,
		})
		if passErr != nil {
			warns = append(warns, "the children's opening records were not all transferred: "+passErr.Error())
		}
	}
	if rep.Session != sum.Name {
		place := agyPlace(sum)
		if err := role.Move(role.Dir(), place, sum.Name, rep.Session); err != nil {
			warns = append(warns, "the role stayed under the old name: "+err.Error())
		}
		if err := sessionintent.Move(sessionintent.Dir(), place, sum.Name, rep.Session); err != nil {
			warns = append(warns, "the messages stayed under the old name: "+err.Error())
		}
		if err := checklist.Move(checklist.Dir(), place, sum.Name, rep.Session); err != nil {
			warns = append(warns, "the checklist stayed under the old name: "+err.Error())
		}
		warns = append(warns, moveAgyChildren(ctx, sum.Name, rep.Session)...)
		if e.codex != nil {
			for _, child := range e.codex.Children(sum.Name) {
				if err := child.Link.SetParent(child.ID, rep.Session); err != nil {
					warns = append(warns, fmt.Sprintf("child %s stays under %s: %v", child.Name, sum.Name, err))
				}
			}
		}
	}

	detail = fmt.Sprintf("session %s restarted in agy", rep.Session)
	if req.Resume != "" {
		detail += ", going on with conversation " + req.Resume
	} else {
		detail += " with an empty context"
	}
	for _, w := range append(warns, rep.Warnings...) {
		detail += "; WARNING: " + w
	}
	return detail, ownership, nil
}

// moveAgyChildren updates the visual parent of live Gemini children whose
// parent restarted under a new name (such as a Codex parent whose address
// tracks its thread id).
func moveAgyChildren(ctx context.Context, from, to string) []string {
	if from == "" || to == "" || from == to {
		return nil
	}
	var warns []string
	for _, child := range agy.List() {
		if child.Parent != from {
			continue
		}
		if _, err := agyAsk(ctx, child, agy.Request{Op: agy.OpParent, Parent: to}); err != nil {
			warns = append(warns, fmt.Sprintf("Gemini child %s stays under %s: %v", child.Name, from, err))
		}
	}
	return warns
}
