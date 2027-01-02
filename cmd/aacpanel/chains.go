package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/store"
)

func chainStep(params map[string]any) int {
	n, ok := params["step"].(float64)
	if !ok || n < 1 || n > personrequest.StepsMax || n != float64(int(n)) {
		return 0
	}
	return int(n)
}

// The command and directory come from the stored act and its live conversation,
// never from the browser. The executor still checks the real directory.
func (s *Server) runChainCommand(w http.ResponseWriter, r *http.Request, kind action.Kind, target string, params map[string]any) {
	if s.exec == nil {
		http.Error(w, "the executor is unavailable", http.StatusServiceUnavailable)
		return
	}
	reply, err := s.prepareActAnswer(r, params)
	if err != nil {
		actError(w, err)
		return
	}
	defer reply.close()
	row := &reply.lease.Record
	step := chainStep(params)
	spec, err := row.Current(step, "you")
	if err != nil || spec.Command == "" {
		http.Error(w, "this is not the current human command step", http.StatusConflict)
		return
	}
	out := row.Outputs[step-1]
	if kind == action.ActRun {
		if out.Running() {
			writeJSON(w, map[string]any{"ok": true, "logged": true})
			return
		}
		if row.Notice != nil {
			http.Error(w, "the preceding summary still waits for delivery", http.StatusConflict)
			return
		}
		if _, ok := s.actLiveSession(reply.ctx, *row); !ok {
			http.Error(w, "the chain's session is not live", http.StatusConflict)
			return
		}

		now := time.Now().UTC()
		if err := spec.RunWindow(now); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		next := &personrequest.Output{State: "pending", Term: newTermID(), Started: &now}
		if out != nil {
			next.Tail, next.Log = out.Tail, out.Log
			next.WindowSoon, next.WindowOpened = out.WindowSoon, out.WindowOpened
		}
		row.Outputs[step-1] = next
		id := row.ID
		if err := reply.lease.SaveChain(reply.ctx); err != nil {
			actError(w, err)
			return
		}
		if err := s.startChainStep(reply.ctx, id); err != nil {
			actError(w, err)
			return
		}
	} else {
		if !out.Running() {
			http.Error(w, "the step is not running", http.StatusConflict)
			return
		}
		if out.State == "running" {
			// Capture before killing the pane; stopping must retain what the person saw.
			if err := s.peekChainStep(reply.ctx, row); err != nil {
				actError(w, err)
				return
			}
		}
		if err := s.closeChainTerms(reply.ctx, row); err != nil {
			actError(w, err)
			return
		}
		now := time.Now().UTC()
		out.State, out.Ended, out.Exit = "stopped", &now, nil
		if err := reply.lease.SaveChain(reply.ctx); err != nil {
			actError(w, err)
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true, "logged": true})
}

// Every operation that changes the host goes through the append-only journal,
// written before it is asked for. Command text stays in the act, outside it.
func (s *Server) chainExec(ctx context.Context, req action.Request, params map[string]any) (action.Response, error) {
	if s.exec == nil {
		return action.Response{}, errors.New("the executor is unavailable")
	}
	id, err := s.logChainAttempt(ctx, req, params)
	if err != nil {
		return action.Response{}, err
	}
	if req.ID == "" {
		req.ID = requestID(id)
	}
	resp, outcome, err := s.askChainExec(ctx, req)
	if save := s.db.LogResult(ctx, id, outcome); save != nil {
		return resp, errors.Join(err, save)
	}
	return resp, err
}

// readChainTerm is a read of a step's terminal. A running step is read every
// two seconds, for hours at times, and a journal of those reads would bury
// what people and sessions did, so only a refused one is written there.
func (s *Server) readChainTerm(ctx context.Context, req action.Request, params map[string]any) (action.Response, error) {
	if s.exec == nil {
		return action.Response{}, errors.New("the executor is unavailable")
	}
	req.ID = requestID(0)
	resp, outcome, err := s.askChainExec(ctx, req)
	if err == nil {
		return resp, nil
	}
	id, save := s.logChainAttempt(ctx, req, params)
	if save == nil {
		save = s.db.LogResult(ctx, id, outcome)
	}
	if save != nil {
		return resp, errors.Join(err, save)
	}
	return resp, err
}

func (s *Server) logChainAttempt(ctx context.Context, req action.Request, params map[string]any) (int64, error) {
	r := automaticRequest(context.WithValue(ctx, automaticActionKey{}, "request chain"))
	return s.logActionAttempt(r, string(req.Kind), req.Target, params)
}

func (s *Server) askChainExec(ctx context.Context, req action.Request) (action.Response, store.ActionOutcome, error) {
	req.Device = "panel"
	resp, err := s.doAction(ctx, req)
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: resp.Detail, Duration: time.Duration(resp.DurationMs) * time.Millisecond}
	if err != nil {
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
	} else if !resp.OK {
		outcome.Result, outcome.Error = store.ActionFailed, resp.Error
		err = errors.New(resp.Error)
	}
	return resp, outcome, err
}

func (s *Server) startChainStep(ctx context.Context, id string) error {
	lease, err := s.db.LockChain(ctx, id)
	if err != nil {
		return err
	}
	defer lease.Close(ctx)
	row := &lease.Record
	if !row.Chain() || row.State != "open" {
		return nil
	}
	out := row.Outputs[*row.Step-1]
	if out == nil || out.State != "pending" || out.Term == "" {
		return nil
	}
	live, ok := s.actLiveSession(ctx, *row)
	if !ok {
		return errors.New("the chain's conversation has no live session")
	}
	_, err = s.chainExec(ctx, action.Request{ID: out.Term + "-start", Kind: action.TermStart, Target: out.Term, Place: live.CWD, TermCommand: row.Body.Chain[*row.Step-1].Command}, map[string]any{"act": row.ID, "step": *row.Step, "place": live.CWD})
	if err != nil {
		return err
	}
	out.State = "running"
	return lease.SaveChain(ctx)
}

func (s *Server) peekChainStep(ctx context.Context, row *act.Record) error {
	out := row.Outputs[*row.Step-1]
	resp, err := s.readChainTerm(ctx, action.Request{Kind: action.TermPeek, Target: out.Term, Capture: &action.ActLog{Act: row.ID, Step: *row.Step}}, map[string]any{"act": row.ID, "step": *row.Step})
	if err != nil {
		if resp.Code == action.TermNotFound {
			code := -1
			out.Exit = &code
			out.Note = "The terminal was closed before its exit status was read."
			return nil
		}
		return err
	}
	if resp.TermPeek == nil {
		return errors.New("the executor returned no terminal capture")
	}
	peek := resp.TermPeek
	out.Tail, out.Log = personrequest.Tail(peek.Tail), peek.Log
	if peek.Dead {
		code := peek.Status
		out.Exit = &code
	}
	return nil
}

// A terminal the person already closed from the Terminals screen counts as closed.
func (s *Server) closeChainTerm(ctx context.Context, row *act.Record, out *personrequest.Output) error {
	if resp, err := s.chainExec(ctx, action.Request{Kind: action.TermClose, Target: out.Term}, map[string]any{"act": row.ID}); err != nil && resp.Code != action.TermNotFound {
		return err
	}
	out.Term = ""
	return nil
}

func (s *Server) closeChainTerms(ctx context.Context, row *act.Record) error {
	for _, out := range row.Outputs {
		if out == nil || out.Term == "" {
			continue
		}
		if err := s.closeChainTerm(ctx, row, out); err != nil {
			return err
		}
	}
	return nil
}

// A step's terminal lives only while its step runs. Once its exit status is
// read, the capture is in the step's log and its tail in the output, and
// remain-on-exit would leave a dead pane on the Terminals screen for as long as
// the chain waits on an agent or a failed step. A reserved terminal that has
// not started yet is a launch in progress and stays.
func (s *Server) closeEndedChainTerms(ctx context.Context, row *act.Record) error {
	for _, out := range row.Outputs {
		if out == nil || out.Term == "" || out.Running() {
			continue
		}
		if err := s.closeChainTerm(ctx, row, out); err != nil {
			return err
		}
	}
	return nil
}

func chainHasTerms(row *act.Record) bool {
	for _, out := range row.Outputs {
		if out != nil && out.Term != "" {
			return true
		}
	}
	return false
}

func (s *Server) answerChain(w http.ResponseWriter, r *http.Request, reply *actReply, params map[string]any) {
	row := &reply.lease.Record
	step := chainStep(params)
	spec, err := row.Current(step, "you")
	if err != nil || (reply.answer == "done" && spec.Command != "") {
		http.Error(w, "Done applies only to the current human step without a command", http.StatusConflict)
		return
	}
	if out := row.Outputs[step-1]; reply.answer == "cant" && out.Running() {
		http.Error(w, "stop the command before declining its step", http.StatusConflict)
		return
	}
	if err := personrequest.ValidateAnswer(reply.answer, reply.note); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, hasLive := s.actLiveSession(reply.ctx, *row)
	if row.Notice != nil && hasLive {
		http.Error(w, "the preceding summary still waits for delivery", http.StatusConflict)
		return
	}
	note := strings.TrimSpace(reply.note)
	row.Advance(map[string]string{"done": "done", "cant": "cant"}[reply.answer], note, time.Now().UTC())
	row.AnsweredBy = "person"
	if hasLive {
		s.chainAdvanced(reply.ctx, reply.lease)
	} else {
		row.Notice = nil
		if !row.Open() {
			row.Answer = &act.Answer{Outcome: reply.answer, Note: note, Undelivered: true}
		}
	}
	if !row.Open() {
		if err := s.closeChainTerms(reply.ctx, row); err != nil {
			actError(w, err)
			return
		}
	}
	id := row.ID
	if err := reply.lease.SaveChain(reply.ctx); err != nil {
		actError(w, err)
		return
	}
	if !hasLive {
		writeJSON(w, map[string]any{"ok": true, "logged": true, "undelivered": true, "detail": "the chain step was recorded; no live session to deliver to"})
		return
	}
	if err := s.deliverChainNotice(reply.ctx, id); err != nil {
		log.Printf("chain notice: %v", err)
	}
	writeJSON(w, map[string]any{"ok": true, "logged": true})
}

// cancelChain closes a chain for the person from its card, whatever step it
// stands on and whether or not it failed. A running command is captured
// before its terminal goes, as Stop does, every terminal of the chain is
// closed, and the session gets the summary that says the person cancelled
// it when it is live; when no session is live, the chain closes undelivered.
func (s *Server) cancelChain(w http.ResponseWriter, r *http.Request, target string, params map[string]any) {
	reply, err := s.prepareActAnswer(r, params)
	if err != nil {
		actError(w, err)
		return
	}
	defer reply.close()
	row := &reply.lease.Record
	if !row.Chain() {
		http.Error(w, "only a request chain is cancelled from its card", http.StatusConflict)
		return
	}
	note := strings.TrimSpace(reply.note)
	if utf8.RuneCountInString(note) > personrequest.NoteMax {
		http.Error(w, "the reason is longer than 2000 characters", http.StatusBadRequest)
		return
	}
	_, hasLive := s.actLiveSession(reply.ctx, *row)
	if row.Notice != nil && hasLive {
		http.Error(w, "the preceding summary still waits for delivery", http.StatusConflict)
		return
	}
	if (chainHasTerms(row) || hasLive) && s.exec == nil {
		http.Error(w, "the executor is unavailable", http.StatusServiceUnavailable)
		return
	}
	now := time.Now().UTC()
	if out := row.Outputs[*row.Step-1]; out.Running() {
		if out.State == "running" {
			if err := s.peekChainStep(reply.ctx, row); err != nil {
				actError(w, err)
				return
			}
		}
		out.State, out.Ended, out.Exit = "stopped", &now, nil
	}
	if err := s.closeChainTerms(reply.ctx, row); err != nil {
		actError(w, err)
		return
	}
	reply.lease.CancelChain(now, note)
	if !hasLive {
		row.Notice = nil
		row.Answer.Undelivered = true
	}
	id := row.ID
	if err := reply.lease.SaveChain(reply.ctx); err != nil {
		actError(w, err)
		return
	}
	if !hasLive {
		writeJSON(w, map[string]any{"ok": true, "logged": true, "undelivered": true, "detail": "the chain was cancelled; no live session to deliver to"})
		return
	}
	if err := s.deliverChainNotice(reply.ctx, id); err != nil {
		log.Printf("chain notice: %v", err)
	}
	writeJSON(w, map[string]any{"ok": true, "logged": true})
}

func (s *Server) chainAdvanced(ctx context.Context, lease *store.ActAnswer) {
	row := &lease.Record
	if row.WakesAgent() {
		lease.QueueNotice()
		return
	}
	if from, _ := row.CommandWindow(); from != "" {
		return
	}
	if s.push != nil && s.host != nil {
		if live, ok := s.actLiveSession(ctx, *row); ok {
			s.push.Send(notify.Requested(notify.Session{ID: live.SessionID, Name: live.Name, CWD: live.CWD}, row.ID, row.Title))
		}
	}
}

func (s *Server) deliverChainNotice(ctx context.Context, id string) error {
	lease, err := s.db.LockChain(ctx, id)
	if err != nil {
		return err
	}
	defer lease.Close(ctx)
	row := &lease.Record
	if row.Notice == nil {
		return nil
	}
	live, ok := s.actLiveSession(ctx, *row)
	if !ok {
		return errors.New("the chain's recipient is not live")
	}
	if err := s.automaticAction(context.WithValue(ctx, automaticActionKey{}, "request chain"), string(action.SessionSend), live.Name, map[string]any{"text": row.Notice.Text, "messageId": row.Notice.ID}); err != nil {
		return err
	}
	row.Notice = nil
	return lease.SaveChain(ctx)
}

func (s *Server) runChains(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := s.pollChains(ctx); err != nil {
			log.Printf("request chains: %v", err)
		}
	}
}

func (s *Server) pollChains(ctx context.Context) error {
	rows, err := s.db.ActiveChains(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := s.pollChain(ctx, row.ID); err != nil {
			log.Printf("chain %s: %v", row.ID, err)
		}
	}
	return nil
}

func (s *Server) pollChain(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	if err := s.pushChainWindow(ctx, id, time.Now().UTC()); err != nil {
		return err
	}
	if err := s.startChainStep(ctx, id); err != nil {
		return err
	}
	lease, err := s.db.LockChain(ctx, id)
	if err != nil {
		return err
	}
	defer lease.Close(ctx)
	row := &lease.Record
	if row.CommandScheduled(time.Now()) && row.Notice == nil {
		hasTerm := false
		for _, out := range row.Outputs {
			hasTerm = hasTerm || (out != nil && out.Term != "")
		}
		if !hasTerm {
			return nil
		}
	}
	if row.State == "open" {
		out := row.Outputs[*row.Step-1]
		if out != nil && out.State == "running" {
			if err := s.peekChainStep(ctx, row); err != nil {
				return err
			}
			if out.Exit != nil {
				outcome := "done"
				if *out.Exit != 0 {
					outcome = "failed"
				}
				row.Advance(outcome, "", time.Now().UTC())
				s.chainAdvanced(ctx, lease)
			}
		}
	}
	if !row.Open() {
		if err := s.closeChainTerms(ctx, row); err != nil {
			return err
		}
	}
	// A terminal that did not close keeps its term and is tried again on the
	// next poll. It must not roll back the step just advanced: the next poll
	// would advance it again and push the following human step a second time.
	ended := s.closeEndedChainTerms(ctx, row)
	if err := lease.SaveChain(ctx); err != nil {
		return err
	}
	return errors.Join(ended, s.deliverChainNotice(ctx, id))
}

func (s *Server) pushChainWindow(ctx context.Context, id string, now time.Time) error {
	if s.push == nil || s.host == nil {
		return nil
	}
	lease, err := s.db.LockChain(ctx, id)
	if err != nil {
		return err
	}
	defer lease.Close(ctx)
	row := &lease.Record
	fromText, untilText := row.CommandWindow()
	if fromText == "" || row.CommandRunning() {
		return nil
	}
	live, ok := s.actLiveSession(ctx, *row)
	if !ok {
		return nil
	}
	from, _ := time.Parse(time.RFC3339, fromText)
	until, _ := time.Parse(time.RFC3339, untilText)
	soon := from.Add(-5 * time.Minute)
	if now.Before(soon) {
		return nil
	}
	index := *row.Step - 1
	out := row.Outputs[index]
	if out == nil {
		out = &personrequest.Output{State: "pending"}
		row.Outputs[index] = out
	}
	var messages []notify.Message
	session := notify.Session{ID: live.SessionID, Name: live.Name, CWD: live.CWD}
	closed := !until.IsZero() && !now.Before(until)
	changed := false
	if !out.WindowSoon {
		out.WindowSoon = true
		changed = true
		if !row.Created.After(soon) && now.Before(from) && !closed {
			messages = append(messages, notify.CommandWindow(session, row.ID, row.Title, *row.Step, personrequest.WindowTime(fromText), false))
		}
	}
	if !now.Before(from) && !out.WindowOpened {
		out.WindowOpened = true
		changed = true
		if !closed {
			messages = append(messages, notify.CommandWindow(session, row.ID, row.Title, *row.Step, personrequest.WindowTime(fromText), true))
		}
	}
	if !changed {
		return nil
	}
	// Spending the marks before delivery bounds pushes across restarts. A crash
	// between commit and send can lose a push, but cannot send it twice.
	if err := lease.SaveChain(ctx); err != nil {
		return err
	}
	for _, message := range messages {
		s.push.Send(message)
	}
	return nil
}

func (s *Server) operateChain(w http.ResponseWriter, r *http.Request, caller host.LiveSession, input act.Input) {
	lease, err := s.db.LockAct(r.Context(), input.ID)
	if err != nil {
		actError(w, err)
		return
	}
	defer lease.Close(r.Context())
	row := &lease.Record
	if row.Kind == "claim" {
		http.Error(w, "withdraw a claim with send_to_session and outcome withdraw", http.StatusConflict)
		return
	}
	owned, err := s.actOwnedByCaller(r.Context(), *row, caller)
	if err != nil {
		actError(w, err)
		return
	}
	if !owned {
		http.Error(w, "the act belongs to another session or project", http.StatusConflict)
		return
	}
	if !row.Chain() {
		if !input.Withdraw {
			http.Error(w, "this act is not a chain", http.StatusConflict)
			return
		}
		if err := lease.Withdraw(r.Context(), caller.Name); err != nil {
			actError(w, err)
			return
		}
		writeJSON(w, map[string]string{"id": input.ID, "message": "Withdrawn request " + input.ID + ". End the turn if no independent work remains."})
		return
	}
	now := time.Now().UTC()
	closed := *row.Step
	switch {
	case input.Withdraw:
		if err := s.closeChainTerms(r.Context(), row); err != nil {
			actError(w, err)
			return
		}
		lease.WithdrawChain(now, caller.Name)
	case input.Reopen != 0:
		if row.State != "failed" || *row.Step != input.Reopen || row.Body.Chain[*row.Step-1].Who != "you" {
			http.Error(w, "only the failed human step can be reopened", http.StatusConflict)
			return
		}
		if err := s.closeChainTerms(r.Context(), row); err != nil {
			actError(w, err)
			return
		}
		row.Conversation, row.Session = caller.SessionID, caller.Name
		row.State, row.Notice = "open", nil
		row.Outputs[*row.Step-1].State = "pending"
		s.chainAdvanced(r.Context(), lease)
	default:
		if _, err := row.Current(input.Step, "agent"); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		row.Conversation, row.Session = caller.SessionID, caller.Name
		row.Advance(input.Outcome, strings.TrimSpace(input.Note), now)
		row.AnsweredBy = caller.Name
		s.chainAdvanced(r.Context(), lease)
		if !row.Open() {
			if err := s.closeChainTerms(r.Context(), row); err != nil {
				actError(w, err)
				return
			}
		}
	}
	message := row.NextMessage(closed)
	if input.Withdraw {
		message = "Withdrawn request " + input.ID + ". End the turn if no independent work remains."
	}
	if input.Reopen != 0 {
		message = fmt.Sprintf("Step %d is the person's — end the turn.", input.Reopen)
	}
	if err := lease.SaveChain(r.Context()); err != nil {
		actError(w, err)
		return
	}
	if err := s.deliverChainNotice(r.Context(), input.ID); err != nil {
		log.Printf("chain notice: %v", err)
	}
	writeJSON(w, map[string]string{"id": input.ID, "message": message})
}

func (s *Server) runChainAction(w http.ResponseWriter, r *http.Request, kind action.Kind, target string, params map[string]any) {
	s.chainHumanAction(w, r, kind, target, params, func(out http.ResponseWriter) { s.runChainCommand(out, r, kind, target, params) })
}

func (s *Server) chainHumanAction(w http.ResponseWriter, r *http.Request, kind action.Kind, target string, params map[string]any, run func(http.ResponseWriter)) {
	// A note or a reason stays out of the journal: it is the person's words to
	// the session, as a message is.
	clean := map[string]any{"act": params["act"]}
	if step, ok := params["step"]; ok {
		clean["step"] = step
	}
	if answer, ok := params["answer"].(string); ok {
		clean["answer"] = answer
	}
	id, err := s.logActionAttempt(r, string(kind), target, clean)
	if err != nil {
		actError(w, err)
		return
	}
	out := &actionReply{header: make(http.Header)}
	run(out)
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: "the chain action was accepted"}
	if out.status != http.StatusOK {
		outcome.Result, outcome.Error = store.ActionFailed, strings.TrimSpace(out.String())
	} else {
		var body struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(out.Bytes(), &body) == nil && body.Detail != "" {
			outcome.Detail = body.Detail
		}
	}
	if err := s.db.LogResult(context.WithoutCancel(r.Context()), id, outcome); err != nil {
		log.Printf("chain action journal: %v", err)
	}
	for k, v := range out.header {
		w.Header()[k] = v
	}
	w.WriteHeader(out.status)
	w.Write(out.Bytes())
}
