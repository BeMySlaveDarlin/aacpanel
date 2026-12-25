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
	"aacpanel/internal/store"
)

// cancelPatience is how long a cancel waits for the cycles to let it in: the
// tick holds them for as long as a restart or a conversion it carries out runs.
var cancelPatience = 10 * time.Second

const cancelRetry = 50 * time.Millisecond

// cycleAct is what a preparation cycle has the host do at this moment.
type cycleAct struct {
	conversation string
	kind         action.Kind
}

// preparationName is what the person calls the end a cycle prepares for.
func preparationName(c store.RestartCycle) string {
	switch c.Finish {
	case store.PrepareClose:
		return "close"
	case store.PrepareFinalize:
		return "wrap-up"
	case store.PrepareReset:
		return "context reset"
	case store.PrepareConvert:
		return "conversion"
	default:
		return "restart"
	}
}

func cancelledNote(c store.RestartCycle) string {
	return "The person has cancelled the " + preparationName(c) + " the panel asked you to prepare for. " +
		"This session goes on with the context it has: do not call session_ready. " +
		"Go on with the work you were doing before the panel asked; if there was none, end the turn. " +
		"Start background work you stopped for it again only if it is still needed."
}

// cancelPreparation calls off what the service prepares a session for. The
// cycle is found by its conversation, by the name of its session where the
// request names none, and need not be live: what hangs is often asleep or gone
// from the snapshot. The cancel holds in the database before the session hears
// of it, so a session that cannot be told is still not restarted.
func (s *Server) cancelPreparation(w http.ResponseWriter, r *http.Request, target string, params map[string]any) {
	if s.db == nil {
		http.Error(w, "the preparation cycle is unavailable", http.StatusServiceUnavailable)
		return
	}
	conversation, _ := params["conversation"].(string)
	if _, named := params["conversation"]; (named || target == "") && conversation == "" {
		http.Error(w, "a cancel needs a session or the id of its conversation", http.StatusBadRequest)
		return
	}
	// The person may put the phone away while the cycles are busy: a cancel
	// once asked for goes through.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), cancelPatience+execTimeout)
	defer cancel()
	r = r.Clone(ctx)
	c, why, err := s.activePreparation(ctx, target, conversation)
	if err != nil {
		historyError(w, err)
		return
	}
	if why != "" {
		http.Error(w, why, http.StatusConflict)
		return
	}
	id, err := s.logActionAttempt(r, string(action.SessionPrepareCancel), c.Session,
		map[string]any{"conversation": c.Conversation, "finish": c.Finish})
	if err != nil {
		historyError(w, err)
		return
	}
	detail, why, err := s.callOff(ctx, c)
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: detail}
	if err != nil {
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
	} else if why != "" {
		outcome.Result, outcome.Error = store.ActionRejected, why
	}
	if logErr := s.db.LogResult(ctx, id, outcome); logErr != nil {
		log.Printf("%s journal: %v", action.SessionPrepareCancel, logErr)
	}
	switch {
	case err != nil:
		historyError(w, err)
	case why != "":
		http.Error(w, why, http.StatusConflict)
	default:
		writeJSON(w, map[string]any{"ok": true, "logged": true, "detail": detail})
	}
}

// activePreparation finds the cycle a cancel is about, or why there is none.
func (s *Server) activePreparation(ctx context.Context, target, conversation string) (store.RestartCycle, string, error) {
	cycles, err := s.db.RestartCycles(ctx)
	if err != nil {
		return store.RestartCycle{}, "", err
	}
	var found []store.RestartCycle
	for _, c := range cycles {
		if !c.Done && (c.Conversation == conversation || (conversation == "" && c.Session == target)) {
			found = append(found, c)
		}
	}
	name := target
	if name == "" {
		name = "conversation " + conversation
	}
	switch len(found) {
	case 0:
		return store.RestartCycle{}, "nothing is being prepared for " + name + ": there is nothing to cancel", nil
	case 1:
		return found[0], "", nil
	default:
		return store.RestartCycle{}, "several conversations of " + name + " are being prepared: name the one to cancel", nil
	}
}

// callOff cancels the cycle between two steps of the tick, and says what
// became of the session, or why it was too late.
func (s *Server) callOff(ctx context.Context, c store.RestartCycle) (detail, why string, err error) {
	if !s.pausesWithin(ctx, cancelPatience) {
		act := s.cycleActs.Load()
		if act != nil && act.conversation == c.Conversation && act.kind != action.SessionSend {
			return "", fmt.Sprintf("the panel is carrying out the %s of %s right now: it is too late to cancel it",
				preparationName(c), c.Session), nil
		}
		return "", fmt.Sprintf("the panel is busy with another action: the %s of %s is not cancelled, try again in a moment",
			preparationName(c), c.Session), nil
	}
	defer s.pauseMu.Unlock()
	name := preparationName(c)
	c, cancelled, err := s.db.CancelPreparation(ctx, c.Conversation, time.Now())
	if err != nil {
		return "", "", err
	}
	if !cancelled {
		return "", "the " + name + " was over before the cancel reached it", nil
	}
	name = preparationName(c)
	log.Printf("%s of %s: cancelled by the person", name, c.Session)
	switch {
	case c.RecoveredSession != "" && c.Finish == store.PrepareConvert:
		return fmt.Sprintf("The conversion has already opened %s: the panel stops closing the old session, and both sessions stay open.",
			c.RecoveredSession), "", nil
	case c.RecoveredSession != "":
		return fmt.Sprintf("The %s has already opened %s: the panel stops trying to hand it its first message.", name, c.RecoveredSession), "", nil
	case !c.Commanded:
		return fmt.Sprintf("The %s is cancelled before the session was asked to prepare.", name), "", nil
	}
	if err := s.tellCancelled(ctx, c, time.Now()); err != nil {
		return fmt.Sprintf("The %s is cancelled, but the session was not told: %v.", name, err), "", nil
	}
	return fmt.Sprintf("The %s is cancelled; the session is told to go on with its work.", name), "", nil
}

// pausesWithin takes pauseMu unless its holder keeps it for longer than wait.
func (s *Server) pausesWithin(ctx context.Context, wait time.Duration) bool {
	late := time.After(wait)
	for !s.pauseMu.TryLock() {
		select {
		case <-ctx.Done():
			return false
		case <-late:
			return false
		case <-time.After(cancelRetry):
		}
	}
	return true
}

// tellCancelled has the session go on once what it prepared for is off, the
// way the command to prepare reached it, or says why it was not told.
func (s *Server) tellCancelled(ctx context.Context, c store.RestartCycle, now time.Time) error {
	if s.exec == nil || s.host == nil {
		return errors.New("the executor is not configured")
	}
	raw, err := s.host.JSON()
	if err != nil {
		return err
	}
	var snap restartCensus
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	if now.Sub(time.Unix(snap.At, 0)) > restartSnapshotAge {
		return errors.New("what the panel knows of it is out of date")
	}
	pauses, err := s.sessionPauses(ctx)
	if err != nil {
		return err
	}
	for _, row := range snap.Sessions {
		if row.SessionID != c.Conversation {
			continue
		}
		_, paused := pauseConversation(pauses, row.SessionID)
		if why := untellable(row, paused); why != "" {
			return errors.New(why)
		}
		c.Session = row.Name
		req, params := cycleRequest(c, restartStep{Kind: action.SessionSend, Text: preparationMessage(c, cancelledNote(c))})
		_, err := s.restartDelivery(ctx, req, params, nil)
		return err
	}
	return errors.New("it is not live")
}

// untellable says why a message now would harm the session: it would answer
// for the person what waits for them, wake a paused session, or be typed over
// whatever a busy terminal shows. A turn on the stream takes it as it runs.
func untellable(s restartSession, paused bool) string {
	switch {
	case !managedLiveSession(s.LiveSession):
		return "the panel does not write to it"
	case paused || s.Pause != nil:
		return "it is paused, and a message would wake it"
	case len(s.Ask) > 0 && string(s.Ask) != "null":
		return "a question is open in it"
	case len(s.Permission) > 0 && string(s.Permission) != "null":
		return "it waits for a permission"
	case s.Waiting != "" || s.Status == "waiting":
		return "it waits for the person"
	case s.Transport != "stream" && !s.idle():
		return "it runs a turn in tmux"
	}
	return ""
}
