package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/contours"
	"aacpanel/internal/guards"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/schema"
	"aacpanel/internal/session"
	"aacpanel/internal/store"
)

const (
	restartEvery       = 5 * time.Second
	restartGrace       = 5 * time.Minute
	restartKeep        = 7 * 24 * time.Hour
	restartSnapshotAge = 30 * time.Second
	restartAttempts    = 3
	// restartResumed is how long a conversation must outlive its finished
	// cycle to count as resumed: right after a restart the snapshot may still
	// list the old conversation on its way out.
	restartResumed = 2 * restartGrace
)

const savePreparation = "Start no new work, background included. Update the task registry, save a handoff using the project's finalize skill if it has one, " +
	"and commit completed work. Cleanly stop your background commands, agents, workflows and panel observers. "

const restartCommand = "This session has reached its project's context cap. The panel will restart it with an empty context. " + savePreparation +
	"Then call session_ready (mcp__aacpanel__session_ready), optionally with intent for the fresh session's first message, " +
	"and end the turn. Do not call session_restart. Do this silently: do not tell the person about the context, the cap or the restart."

const manualRestartCommand = "The person has asked the panel to restart this session with an empty context. " + savePreparation +
	"Then call session_ready (mcp__aacpanel__session_ready), optionally with intent for the fresh session's first message, " +
	"and end the turn. Do not call session_restart."

const resetCommand = "The person has asked the panel to reset this session's context with a handoff without restarting its process. " + savePreparation +
	"Then call session_ready (mcp__aacpanel__session_ready), optionally with intent for the fresh context's first message, " +
	"and end the turn. Do not call session_restart or close this session."

const saveWorkCommand = savePreparation +
	"Then call session_ready (mcp__aacpanel__session_ready) and end the turn. Do not close or restart this session yourself."

const closeCommand = "The person has asked the panel to save and close this session. " + saveWorkCommand
const finalizeCommand = "The person has asked the panel to wrap up this session and leave it open. " + saveWorkCommand

func cycleWaitingReminder(lead, call, force, doNot string) string {
	return lead + " Finish saving the task registry and handoff, commit completed work, " +
		"and stop your background commands, agents, workflows and panel observers. " + call +
		force + " " + doNot
}

func cycleWorkReminder(work, force, doNot string) string {
	return "Readiness was accepted, but this session still has " + work + " at work. " +
		"Cleanly stop that work, then end the turn and wait." + force + " " + doNot
}

func preparationReminder(c store.RestartCycle, work string) string {
	force := ""
	if c.Finish == store.PrepareClose {
		force = " The panel will close this session even if preparation is unfinished five minutes after this reminder."
	}
	if work != "" {
		return cycleWorkReminder(work, force, "Do not close or restart this session yourself.")
	}
	return cycleWaitingReminder("The panel is waiting for session_ready.", "Call session_ready and end the turn.",
		force, "Do not close or restart this session yourself.")
}

var restartReminder = cycleWaitingReminder(
	"The panel is waiting for session_ready.",
	"Call session_ready, optionally with intent, and end the turn.",
	" The panel will restart this session even if preparation is unfinished five minutes after this reminder.",
	"Do not call session_restart or tell the person about the context, the cap or the restart.",
)

func restartWorkReminder(work string) string {
	return cycleWorkReminder(
		work,
		" The panel will restart this session even if that work is unfinished five minutes after this reminder.",
		"Do not call session_restart or tell the person about the context, the cap or the restart.",
	)
}

const resetReminder = "The panel is waiting for session_ready. Finish saving the task registry and handoff, commit completed work, " +
	"and stop your background commands, agents, workflows and panel observers. Call session_ready, optionally with intent, and end the turn. " +
	"The panel will reset this session's context even if preparation is unfinished five minutes after this reminder. " +
	"Do not call session_restart or close this session."

func resetWorkReminder(work string) string {
	return "Readiness was accepted, but this session still has " + work + " at work. Cleanly stop that work, then end the turn and wait. " +
		"The panel will reset this session's context even if that work is unfinished five minutes after this reminder. " +
		"Do not call session_restart or close this session."
}

func restartMessage(text string) string {
	return action.PanelMessage(action.PanelContextRestart, text)
}

func preparationOrigin(c store.RestartCycle) string {
	switch c.Finish {
	case store.PrepareClose:
		return "session close"
	case store.PrepareFinalize:
		return "session wrap up"
	case store.PrepareConvert:
		return action.PanelSessionConvert
	case store.PrepareReset:
		return action.PanelSessionReset
	default:
		return action.PanelContextRestart
	}
}

func preparationMessage(c store.RestartCycle, text string) string {
	return action.PanelMessage(preparationOrigin(c), text)
}

// resetOpening is the first message of the context a reset clears, signed as
// the cycle's other messages are: the panel composed it from the handoff and
// the intents, and the person did not type it.
func resetOpening(c store.RestartCycle, text string) string {
	return action.PanelOpening(preparationOrigin(c), text)
}

type restartSession struct {
	host.LiveSession
	TurnOver      bool            `json:"turnOver"`
	LastRequestAt string          `json:"lastRequestAt"`
	LastTurnAt    string          `json:"lastTurnAt"`
	Status        string          `json:"status"`
	StatusAt      int64           `json:"statusUpdatedAt"`
	Waiting       string          `json:"waitingFor"`
	Ask           json.RawMessage `json:"ask"`
	Permission    json.RawMessage `json:"permission"`
	Pct           *float64        `json:"pct"`
	Limit         float64         `json:"limit"`
	LimitKnown    *bool           `json:"limitKnown"`
	Work          json.RawMessage `json:"work"`
	Pause         *pauseAlarm     `json:"pauseAlarm"`
	LimitHit      *limitHit       `json:"limitHit"`
}

// limitHit accepts both Claude's {"at": "..."} object and Gemini's (agy) plain
// RFC3339 timestamp string so neither format breaks restartCensus decoding.
type limitHit struct {
	At string `json:"at"`
}

func (l *limitHit) UnmarshalJSON(data []byte) error {
	var stamp string
	if err := json.Unmarshal(data, &stamp); err == nil {
		l.At = stamp
		return nil
	}
	var obj struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	l.At = obj.At
	return nil
}

// refusedSince tells whether the subscription refused the session's last
// answer after t: until its limit window starts over, the session answers
// every message with the limit and can neither save nor say it is ready.
func (s restartSession) refusedSince(t time.Time) bool {
	if s.LimitHit == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, s.LimitHit.At)
	return err == nil && at.After(t)
}

func (s restartSession) idle() bool {
	return (s.Status == "idle" || (s.Status == "busy" && s.TurnOver)) && s.Waiting == "" &&
		(len(s.Ask) == 0 || string(s.Ask) == "null") &&
		(len(s.Permission) == 0 || string(s.Permission) == "null")
}

type restartStep struct {
	Kind   action.Kind
	Text   string
	Anyway bool
}

type restartCensus struct {
	At       int64            `json:"sessionsAt"`
	Sessions []restartSession `json:"sessions"`
}

// cycleSpec parameterizes the shared save-ready state machine across restart,
// close, wrap-up and agent conversion without duplicating its timing rules.
type cycleSpec struct {
	finish   action.Kind
	command  string
	reminder func(work string) string
	canForce bool
	anyway   bool
}

func nextCycleStep(c store.RestartCycle, spec cycleSpec, s restartSession, snapshotAt, now time.Time) restartStep {
	if c.Done || (c.AttemptedAt != nil && now.Before(c.AttemptedAt.Add(restartGrace))) {
		return restartStep{}
	}
	if !c.Commanded {
		if s.idle() {
			return restartStep{Kind: action.SessionSend, Text: preparationMessage(c, spec.command)}
		}
		return restartStep{}
	}
	// A session that answered the command with its limit will not save
	// before the window starts over: the grace would only hold the action.
	if spec.canForce && s.refusedSince(c.CommandAt) {
		return restartStep{Kind: spec.finish, Text: c.Intent, Anyway: true}
	}
	busy, work := session.BackgroundWork(s.Work)
	readyIdle := c.ReadyAt != nil && snapshotAt.After(*c.ReadyAt) && s.idle()
	if readyIdle && (!busy || spec.anyway) {
		return restartStep{Kind: spec.finish, Text: c.Intent, Anyway: spec.anyway}
	}
	if c.RemindedAt != nil {
		if spec.canForce && !now.Before(c.RemindedAt.Add(restartGrace)) {
			return restartStep{Kind: spec.finish, Text: c.Intent, Anyway: true}
		}
		return restartStep{}
	}
	if readyIdle && busy {
		return restartStep{Kind: action.SessionSend, Text: preparationMessage(c, spec.reminder(work))}
	}
	requestAt, _ := time.Parse(time.RFC3339Nano, s.LastRequestAt)
	if c.ReadyAt == nil && s.idle() && (s.StatusAt > c.CommandAt.UnixMilli() || requestAt.After(c.CommandAt)) && snapshotAt.After(c.CommandAt) {
		return restartStep{Kind: action.SessionSend, Text: preparationMessage(c, spec.reminder(""))}
	}
	return restartStep{}
}

// A snapshot from before readiness cannot prove the tool's turn has ended.
// For a missing reply, the status timestamp proves an intervening turn even
// when the collector did not catch its running state.
func nextRestart(c store.RestartCycle, s restartSession, snapshotAt, now time.Time) restartStep {
	command := restartCommand
	if c.Manual {
		command = manualRestartCommand
	}
	finish := action.SessionRestart
	if c.Finish == store.PrepareClose {
		command, finish = closeCommand, action.SessionClose
	}
	if c.Finish == store.PrepareFinalize {
		command, finish = finalizeCommand, action.SessionReady
	}
	if c.Finish == store.PrepareReset {
		command, finish = resetCommand, action.SessionReset
	}
	spec := cycleSpec{
		finish:   finish,
		command:  command,
		canForce: c.Finish != store.PrepareFinalize,
		reminder: func(work string) string {
			if c.Finish == store.PrepareClose || c.Finish == store.PrepareFinalize {
				return preparationReminder(c, work)
			}
			if c.Finish == store.PrepareReset {
				if work != "" {
					return resetWorkReminder(work)
				}
				return resetReminder
			}
			if work != "" {
				return restartWorkReminder(work)
			}
			return restartReminder
		},
	}
	return nextCycleStep(c, spec, s, snapshotAt, now)
}

// restartPhase is where a cycle stands for the cards: queued until the session
// can take the command, saving while it has the command and the panel waits for
// it to get ready, forcing once it was reminded, with the moment the panel
// restarts it whatever it is doing — a restart that failed is tried again a
// grace after the attempt. Since is when the phase was asked for: when the
// person or the cap asked for a queued cycle, when the session was asked after
// that. A cycle after its restart has no phase.
type restartPhase struct {
	Phase   string `json:"phase"`
	Since   string `json:"since"`
	ForceAt string `json:"forceAt,omitempty"`
	Finish  string `json:"finish,omitempty"`
}

func restartPhaseOf(c store.RestartCycle) *restartPhase {
	if c.Done || (c.Finish == store.PrepareConvert && c.RecoveredSession != "") {
		return nil
	}
	finish := ""
	if c.Finish == store.PrepareClose || c.Finish == store.PrepareFinalize || c.Finish == store.PrepareReset || c.Finish == store.PrepareConvert {
		finish = c.Finish
	}
	since := c.CommandAt.UTC().Format(time.RFC3339)
	if !c.Commanded {
		return &restartPhase{Phase: "queued", Since: since, Finish: finish}
	}
	if c.RemindedAt == nil || c.Finish == store.PrepareFinalize {
		return &restartPhase{Phase: "saving", Since: since, Finish: finish}
	}
	at := c.RemindedAt.Add(restartGrace)
	if c.AttemptedAt != nil && c.AttemptedAt.Add(restartGrace).After(at) {
		at = c.AttemptedAt.Add(restartGrace)
	}
	return &restartPhase{Phase: "forcing", Since: since, ForceAt: at.UTC().Format(time.RFC3339), Finish: finish}
}

func (s *Server) runRestarts(ctx context.Context) {
	tick := time.NewTicker(restartEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.restartOnce(ctx, time.Now()); err != nil {
				log.Printf("context restart: %v", err)
			}
		}
	}
}

func (s *Server) restartOnce(ctx context.Context, now time.Time) error {
	closedName, closedConv, err := s.restartOnceLocked(ctx, now)
	if err == nil && (closedName != "" || closedConv != "") {
		s.declineClosedSessionClaims(ctx, closedName, closedConv)
	}
	return err
}

func (s *Server) restartOnceLocked(ctx context.Context, now time.Time) (string, string, error) {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	if s.host == nil || s.db == nil || s.exec == nil {
		return "", "", nil
	}
	raw, err := s.host.JSON()
	if err != nil {
		return "", "", err
	}
	var snap restartCensus
	if err := json.Unmarshal(raw, &snap); err != nil {
		return "", "", err
	}
	at := time.Unix(snap.At, 0)
	if snap.At == 0 || now.Sub(at) > restartSnapshotAge {
		return "", "", nil
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return "", "", err
	}
	cycles, err := s.db.RestartCycles(ctx)
	if err != nil {
		return "", "", err
	}
	converts, err := s.db.ConvertTargets(ctx)
	if err != nil {
		return "", "", err
	}
	live := make([]string, 0, len(snap.Sessions))
	for _, row := range snap.Sessions {
		live = append(live, row.SessionID)
	}
	if acted, err := s.recoverRestarts(ctx, cycles, snap, now); acted || err != nil {
		return "", "", err
	}
	if err := s.db.PruneRestartCycles(ctx, live, now.Add(-restartKeep)); err != nil {
		return "", "", err
	}
	if err := s.db.PruneConverts(ctx, live, now.Add(-restartKeep)); err != nil {
		return "", "", err
	}
	byID := make(map[string]store.RestartCycle, len(cycles))
	pauses, err := s.sessionPauses(ctx)
	if err != nil {
		return "", "", err
	}
	for _, c := range cycles {
		byID[c.Conversation] = c
	}
	marks, err := s.finalizations(ctx, snap)
	if err != nil {
		return "", "", err
	}
	for _, row := range snap.Sessions {
		if c, exists := byID[row.SessionID]; exists && !c.Done && c.Finish == store.PrepareConvert {
			if conv, ok := converts[row.SessionID]; ok {
				if _, paused := pauseConversation(pauses, row.SessionID); !paused && row.Pause == nil && managedLiveSession(row.LiveSession) {
					acted, err := s.stepConvert(ctx, c, conv, row, snap.Sessions, at, now)
					if acted || err != nil {
						return "", "", err
					}
				}
			}
			continue
		}
		guard, ok, err := s.restartGuard(ctx, row, list, pauses)
		if err != nil {
			return "", "", err
		}
		if !ok {
			continue
		}
		c, exists := byID[row.SessionID]
		if justCancelled(c, now) {
			continue
		}
		if exists && resumedAfter(c, now) {
			c, exists = store.RestartCycle{}, false
		}
		if c.Done && c.Finish == store.PrepareFinalize {
			if _, saved := marks[row.SessionID]; saved {
				continue
			}
			c, exists = store.RestartCycle{}, false
		}
		if !guard.Restart && !c.Manual {
			continue
		}
		startingCap := !exists
		if startingCap {
			if !row.idle() || row.Pct == nil || row.Limit <= 0 || (row.LimitKnown != nil && !*row.LimitKnown) {
				continue
			}
			atCap := *row.Pct >= float64(guard.Cap)-guards.RestartMargin
			idleNearCap := row.StatusAt > 0 && now.Sub(time.UnixMilli(row.StatusAt)) >= guards.RestartIdleAfter &&
				*row.Pct >= float64(guard.Cap)*guards.RestartIdleRatio
			if !atCap && !idleNearCap {
				continue
			}
			c = store.RestartCycle{Conversation: row.SessionID, Session: row.Name, CommandAt: now}
		}
		c.Session = row.Name
		step := nextRestart(c, row, at, now)
		if step.Kind == "" {
			continue
		}
		closed := false
		acted, err := s.runCycleStep(ctx, c, row, step, now, startingCap, "context restart", func(ctx context.Context, c store.RestartCycle, step restartStep) (string, error) {
			err := s.restartAction(ctx, c, step)
			if err == nil && c.Finish == store.PrepareClose && step.Kind == action.SessionClose {
				closed = true
			}
			return "", err
		})
		if err != nil {
			return "", "", err
		}
		if acted {
			if closed {
				return c.Session, c.Conversation, nil
			}
			return "", "", nil
		}
	}
	return "", "", nil
}

// runCycleStep persists a cycle step before delivery, updates the cycle state
// on success, and finishes the cycle once its attempt budget is spent. A
// conversion whose replacement is already live stays open across failed close
// or kill retries up to its attempt budget. Starting a cap cycle uses
// an atomic conditional insert so a concurrent manual preparation cannot be
// overwritten without holding pauseMu in prepareSession.
func (s *Server) runCycleStep(ctx context.Context, c store.RestartCycle, row restartSession, step restartStep, now time.Time, startingCap bool, label string, deliver func(context.Context, store.RestartCycle, restartStep) (string, error)) (bool, error) {
	// Persist before delivery: readiness may arrive immediately, and a
	// service failure must not make a failed attempt retry without a delay.
	replacing := step.Kind == action.SessionRestart || step.Kind == action.SessionReset || step.Kind == action.SessionConvert
	retryingClose := c.Finish == store.PrepareConvert && c.RecoveredSession != ""
	c.AttemptedAt = &now
	if replacing || retryingClose {
		c.Attempts++
	}
	if replacing {
		c.CWD, c.Parent = row.CWD, row.OpenedBy()
	}
	if startingCap {
		started, err := s.db.BeginCapRestart(ctx, c)
		if err != nil {
			return false, err
		}
		if !started {
			return false, nil
		}
	} else if err := s.db.KeepRestartCycle(ctx, c); err != nil {
		return false, err
	}
	deliveryBegan := time.Now()
	if recovered, err := deliver(ctx, c, step); err != nil {
		log.Printf("%s of %s: %v", label, c.Session, err)
		if c.Finish == store.PrepareConvert && recovered != "" && c.RecoveredSession == "" {
			c.RecoveredSession = recovered
			// Count the failed close/kill inside SessionConvert as attempt 1 of
			// the close-retry budget even if opening the replacement took retries.
			c.Attempts = 1
			return true, s.db.KeepRestartCycle(ctx, c)
		}
		if retryingClose {
			if c.Attempts >= restartAttempts {
				reason := fmt.Sprintf("old session %s did not stop after %d attempts (%v); replacement %s stays open",
					c.Session, c.Attempts, err, c.RecoveredSession)
				if ferr := s.finishRestart(ctx, c, reason); ferr != nil {
					return true, ferr
				}
				s.journalCycleFailure(ctx, c, action.SessionConvert, reason)
				return true, nil
			}
			return true, nil
		}
		if replacing && c.Attempts >= restartAttempts {
			return true, s.finishRestart(ctx, c, "attempt limit reached")
		}
		return true, nil
	}
	c.AttemptedAt = nil
	if replacing || step.Kind == action.SessionClose || step.Kind == action.SessionKill || step.Kind == action.SessionReady {
		c.Done = true
	} else if !c.Commanded {
		c.Commanded = true
		c.CommandAt = now
	} else {
		deliveredAt := now.Add(time.Since(deliveryBegan))
		c.RemindedAt = &deliveredAt
	}
	if err := s.db.KeepRestartCycle(ctx, c); err != nil {
		return true, err
	}
	if c.Done && c.Finish == store.PrepareConvert {
		return true, s.db.ClearConvert(ctx, c.Conversation)
	}
	return true, nil
}

// managedLiveSession reports whether a live session can participate in a
// save-ready cycle: managed by the panel, not a background run, with a known
// conversation and a messageable transport.
func managedLiveSession(live host.LiveSession) bool {
	return !live.Outside && live.Transport != "bg" && live.SessionID != "" &&
		!((live.Agent == schema.AgentCodex || live.Agent == schema.AgentAgy) && live.Transport == "tmux")
}

// The cycle and the prompt stamp must agree on which conversations can be
// restarted: a false promise tells a session to stop work and wait forever.
func (s *Server) restartGuard(ctx context.Context, row restartSession, list []store.Profile, pauses []store.SessionPause) (action.Guard, bool, error) {
	if _, paused := pauseConversation(pauses, row.SessionID); paused {
		return action.Guard{}, false, nil
	}
	if row.Pause != nil || !managedLiveSession(row.LiveSession) {
		return action.Guard{}, false, nil
	}
	found, ok := projectAt(list, row.CWD, s.worktreesFor(ctx, list, row.CWD, s.worktrees()), s.db.ProjectRoots())
	if !ok {
		return action.Guard{}, false, nil
	}
	launch, err := store.EffectiveLaunch(found.profile.Launch, found.groupLaunch(), found.project.Launch)
	if err != nil {
		return action.Guard{}, false, err
	}
	values, ok := launchOf(launch)
	if !ok {
		return action.Guard{}, false, nil
	}
	if row.Agent == schema.AgentAgy {
		if values["panelTools"] == false || s.serves(schema.AgentAgy) != nil {
			return action.Guard{}, false, nil
		}
		if found.profile.Name != contours.Personal && found.boundAgent(schema.AgentAgy) == 0 {
			return action.Guard{}, false, nil
		}
	}
	if row.Agent == "" && (values["agent"] == schema.AgentCodex || values["agent"] == schema.AgentAgy) {
		return action.Guard{}, false, nil
	}
	return guardOf(found.project.Path, schema.Effective(nil, values, nil, nil)), true, nil
}

func (s *Server) apiRestartPolicy(w http.ResponseWriter, r *http.Request) {
	if s.db == nil || s.host == nil || s.exec == nil {
		http.Error(w, "the restart cycle is unavailable", http.StatusServiceUnavailable)
		return
	}
	raw, err := s.host.JSON()
	var snap restartCensus
	if err == nil {
		err = json.Unmarshal(raw, &snap)
	}
	if err != nil {
		http.Error(w, "the restart snapshot is unavailable", http.StatusServiceUnavailable)
		return
	}
	policy := struct {
		Automatic bool `json:"automatic"`
		Cap       int  `json:"cap,omitempty"`
	}{}
	// A stale snapshot or one without the conversation yet is not a no: the
	// stamp would tell a session the cycle manages to finalize on a lag.
	known := false
	if snap.At != 0 && time.Since(time.Unix(snap.At, 0)) <= restartSnapshotAge {
		for _, row := range snap.Sessions {
			if row.SessionID == "" || row.SessionID != r.URL.Query().Get("conversation") {
				continue
			}
			list, err := s.db.Profiles(r.Context())
			if err != nil {
				historyError(w, err)
				return
			}
			pauses, err := s.sessionPauses(r.Context())
			if err != nil {
				historyError(w, err)
				return
			}
			guard, ok, err := s.restartGuard(r.Context(), row, list, pauses)
			if err != nil {
				historyError(w, err)
				return
			}
			known = true
			policy.Cap = guard.Cap
			policy.Automatic = ok && guard.Restart && row.Pct != nil && row.Limit > 0 && (row.LimitKnown == nil || *row.LimitKnown)
			cycles, err := s.db.RestartCycles(r.Context())
			if err != nil {
				historyError(w, err)
				return
			}
			for _, cycle := range cycles {
				if cycle.Conversation == row.SessionID && cycle.Done &&
					(justCancelled(cycle, time.Now()) || !resumedAfter(cycle, time.Now())) {
					policy.Automatic = false
					break
				}
			}
			break
		}
	}
	if !known {
		http.Error(w, "the restart cycle does not know this conversation yet", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, policy)
}

// resumedAfter tells whether a conversation the snapshot still holds came back
// after its cycle finished: a resume brought back what the cycle replaced or
// closed. It enters the cycle again like any other conversation, rather than
// running to its window and asking the person for a restart. A finalized
// conversation keeps its own rule, and one whose restart at the cap the person
// cancelled does not enter by itself again.
func resumedAfter(c store.RestartCycle, now time.Time) bool {
	if !c.Done || c.Declined() || c.Finish == store.PrepareFinalize {
		return false
	}
	last := c.CommandAt
	if c.ReadyAt != nil && c.ReadyAt.After(last) {
		last = *c.ReadyAt
	}
	return now.Sub(last) > restartResumed
}

// justCancelled keeps the cap off a conversation right after a cancel: a
// preparation the person asked for long before they cancelled it would leave
// the cap free to restart the session at the very next tick.
func justCancelled(c store.RestartCycle, now time.Time) bool {
	return c.CancelledAt != nil && now.Sub(*c.CancelledAt) <= restartResumed
}

func cycleRequest(c store.RestartCycle, step restartStep) (action.Request, map[string]any) {
	params := map[string]any{"conversation": c.Conversation, "automatic": true}
	if step.Kind == action.SessionSend || step.Kind == action.SessionRestart || step.Kind == action.SessionClose {
		params["chars"] = len([]rune(step.Text))
	}
	if step.Anyway {
		params["anyway"] = true
	}
	req := action.Request{Kind: step.Kind, Target: c.Session, Device: preparationOrigin(c)}
	if step.Kind == action.SessionSend || step.Kind == action.SessionRestart {
		req.Text = step.Text
	}
	return req, params
}

// The cycle uses the same executor protocol and append-only action journal
// as a message or restart from the phone. No host access is added to the service.
func (s *Server) restartAction(ctx context.Context, c store.RestartCycle, step restartStep) error {
	if step.Kind == action.SessionReady {
		return nil
	}
	req, params := cycleRequest(c, step)
	var err error
	if step.Kind == action.SessionClose {
		req.Conversation = c.Conversation
	}
	if step.Kind == action.SessionRestart {
		plan, planErr := s.restartPlan(ctx, c.Session, map[string]any{"conversation": c.Conversation})
		err = planErr
		if err == nil && plan.Project == nil {
			err = errors.New("the automatic restart no longer has a project")
		}
		req.Project, req.Conversation, req.Agent, req.AutoRestart, req.Anyway = plan.Project, c.Conversation, plan.Agent, true, step.Anyway
	}
	if step.Kind == action.SessionReset {
		plan, planErr := s.restartPlan(ctx, c.Session, map[string]any{"conversation": c.Conversation})
		err = planErr
		if err == nil && plan.Project == nil {
			err = errors.New("the context reset no longer has a project")
		}
		var composed string
		if err == nil {
			var live host.LiveSession
			if s.host != nil {
				live, _ = s.host.LiveSessionOf(c.Conversation)
			}
			composed, err = s.composeResetContext(ctx, live, plan.ProjectID, plan.Project.Launch, step.Text)
		}
		req.Project, req.Conversation, req.Agent, req.AutoRestart, req.Anyway, req.Text = plan.Project, c.Conversation, plan.Agent, true, step.Anyway, resetOpening(c, composed)
		params["chars"] = len([]rune(composed))
	}
	_, err = s.restartDelivery(ctx, req, params, err)
	return err
}

func (s *Server) restartDelivery(ctx context.Context, req action.Request, params map[string]any, err error) (action.Response, error) {
	conversation, _ := params["conversation"].(string)
	s.cycleActs.Store(&cycleAct{conversation: conversation, kind: req.Kind})
	defer s.cycleActs.Store(nil)
	ctx, cancel := context.WithTimeout(ctx, action.Timeout(req.Kind, execTimeout))
	defer cancel()
	id, logErr := s.db.LogAttempt(ctx, store.Action{Kind: string(req.Kind), Target: req.Target,
		DeviceName: req.Device, Params: params})
	if logErr != nil {
		return action.Response{}, logErr
	}
	req.ID = requestID(id)
	if err == nil {
		err = req.Validate()
	}
	var resp action.Response
	if err == nil {
		resp, err = s.doAction(ctx, req)
	}
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: resp.Detail, Duration: time.Duration(resp.DurationMs) * time.Millisecond}
	if err == nil && !resp.OK {
		err = errors.New(resp.Error)
	}
	if err != nil {
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
		if errors.Is(err, action.ErrUnavailable) {
			outcome.Result = store.ActionRejected
		}
	} else if s.watch != nil {
		s.watch.Expect(req.Kind, req.Target)
	}
	if logErr := s.db.LogResult(ctx, id, outcome); logErr != nil {
		log.Printf("context restart journal: %v", logErr)
	}
	log.Printf("context restart: %s %s — %s%s", req.Kind, req.Target, outcome.Result, note(outcome.Error))
	// The account of the session runs on its token and the host has none:
	// the session stands, and the person is called to put the token rather
	// than have it start on the sign-in of the account's home.
	if resp.Code == action.NoToken && s.push != nil {
		s.push.Send(notify.TokenMessage(req.Target, resp.Error))
	}
	return resp, err
}

func (s *Server) sessionReady(w http.ResponseWriter, r *http.Request, target string, params map[string]any) {
	if local, _ := r.Context().Value(localKey{}).(bool); !local {
		http.Error(w, "readiness is accepted only on the local listener", http.StatusForbidden)
		return
	}
	if s.db == nil || s.host == nil {
		http.Error(w, "the restart cycle is unavailable", http.StatusServiceUnavailable)
		return
	}
	var ready action.Ready
	raw, err := json.Marshal(params)
	if err == nil {
		err = json.Unmarshal(raw, &ready)
	}
	if err == nil {
		err = ready.Validate()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	live, ok := s.host.LiveSessionOf(ready.Conversation)
	if !ok || (target != "" && target != live.Name) {
		http.Error(w, "readiness needs the live conversation the panel asked", http.StatusConflict)
		return
	}
	if s.readyForShutdown(ready.Conversation) {
		id, err := s.logActionAttempt(r, string(action.SessionReady), live.Name,
			map[string]any{"conversation": ready.Conversation, "chars": len([]rune(ready.Intent)), "shutdown": true})
		logged := err == nil
		if err == nil {
			err = s.db.LogResult(r.Context(), id, store.ActionOutcome{Result: store.ActionOK, Detail: "Readiness accepted for host shutdown; end the turn and wait."})
		}
		if err != nil {
			log.Printf("readiness journal: %v", err)
		}
		writeJSON(w, map[string]any{"ok": true, "detail": "Readiness accepted for host shutdown; end the turn and wait.", "logged": logged})
		return
	}
	accepted, err := s.db.ReadyRestartCycle(r.Context(), ready.Conversation, ready.Intent, time.Now())
	if err != nil {
		historyError(w, err)
		return
	}
	if accepted {
		id, err := s.logActionAttempt(r, string(action.SessionReady), live.Name,
			map[string]any{"conversation": ready.Conversation, "chars": len([]rune(ready.Intent))})
		logged := err == nil
		if err == nil {
			err = s.db.LogResult(r.Context(), id, store.ActionOutcome{Result: store.ActionOK, Detail: "Readiness accepted; end the turn and wait."})
		}
		if err != nil {
			log.Printf("readiness journal: %v", err)
		}
		writeJSON(w, map[string]any{"ok": true, "detail": "Readiness accepted; end the turn and wait.", "logged": logged})
		return
	}
	cycles, err := s.db.RestartCycles(r.Context())
	if err != nil {
		historyError(w, err)
		return
	}
	for _, c := range cycles {
		if c.Conversation == ready.Conversation && c.CancelledAt != nil {
			http.Error(w, "the person has cancelled the "+preparationName(c)+" this session was preparing for: "+
				"it goes on with the context it has; do not call session_ready again and go on with the work", http.StatusConflict)
			return
		}
	}
	http.Error(w, fmt.Sprintf("the panel has not asked conversation %s to prepare; use session_restart for a restart the person asked for", ready.Conversation), http.StatusConflict)
}
