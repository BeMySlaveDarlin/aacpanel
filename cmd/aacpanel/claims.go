package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type claimMail struct {
	ID, Conversation, MessageID            string
	Subject, RawText, Expects, Re, Outcome string
	PeerTarget                             string
	Due                                    *time.Time
}

func claimParams(params map[string]any) bool {
	for _, key := range []string{"expects", "due", "subject", "re", "outcome"} {
		if _, ok := params[key]; ok {
			return true
		}
	}
	return false
}

func readClaimInput(params map[string]any) (act.ClaimInput, error) {
	fields := map[string]any{}
	for _, key := range []string{"expects", "due", "subject", "re", "outcome"} {
		if value, ok := params[key]; ok {
			fields[key] = value
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return act.ClaimInput{}, err
	}
	var input act.ClaimInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return input, err
	}
	if input.Expects == "" && input.Re == "" {
		return input, errors.New("a claim letter needs expects or re")
	}
	return input, input.Validate()
}

type claimSession struct {
	host.LiveSession
	ConfigDir string `json:"configDir"`
	Profile   string `json:"profile"`
}

func (s claimSession) notification() notify.Session {
	return notify.Session{ID: s.SessionID, Name: s.Name, CWD: s.CWD, ConfigDir: s.ConfigDir, Profile: s.Profile}
}

func (s *Server) claimSessions(ctx context.Context) ([]claimSession, error) {
	if s.host == nil {
		return nil, errors.New("claims need the host snapshot")
	}
	raw, err := s.host.JSON()
	if err != nil {
		return nil, err
	}
	raw, err = s.sessionsPaused(ctx, raw)
	if err != nil {
		return nil, err
	}
	var snapshot struct {
		Sessions []claimSession `json:"sessions"`
	}
	err = json.Unmarshal(raw, &snapshot)
	return snapshot.Sessions, err
}

func claimRecipient(rows []claimSession, name string) (claimSession, error) {
	var found claimSession
	var matches []string
	for _, row := range rows {
		if !row.MatchesName(name) {
			continue
		}
		matches = append(matches, fmt.Sprintf("%s (%s)", row.Name, row.SessionID))
		found = row
	}
	if len(matches) > 1 {
		return claimSession{}, fmt.Errorf("session %s is ambiguous: %s", name, strings.Join(matches, "; "))
	}
	if found.SessionID == "" {
		return found, fmt.Errorf("session %s is not live or sleeping", name)
	}
	if found.Outside && (found.Agent == schema.AgentCodex || found.Agent == schema.AgentAgy) {
		return found, fmt.Errorf("session %s is outside the panel", name)
	}
	return found, nil
}

func (s *Server) sendClaim(w http.ResponseWriter, r *http.Request, target string, params map[string]any, term bool) {
	input, err := readClaimInput(params)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.db == nil || s.exec == nil || s.host == nil {
		http.Error(w, "claims need the database, executor and host snapshot", http.StatusServiceUnavailable)
		return
	}
	from, _ := params["from"].(string)
	text, _ := params["text"].(string)
	callerPeer, fromPeer := r.Context().Value(peerKey{}).(*peerEntry)
	if fromPeer && callerPeer == nil {
		fromPeer = false
	}
	form := action.Request{ID: "claim", Kind: action.SessionLetter, Target: target, From: from, Text: text}
	if fromPeer {
		form.From = ""
		form.Origin = action.OriginPeer
		form.FromPeer = &action.PeerSender{
			Name:  callerPeer.Name,
			About: callerPeer.Config.About,
			Inbox: callerPeer.Config.Inbox,
		}
	}
	if form.Target == "" && input.Re != "" {
		form.Target = "claim"
	}
	if sender, ok := params["fromCodex"].(map[string]any); ok && !fromPeer {
		home, _ := sender["home"].(string)
		dir, _ := sender["dir"].(string)
		form.FromCodex = &action.CodexSender{Home: home, Dir: dir}
	}
	if err := form.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var sender host.LiveSession
	var senderName, senderConv string
	if fromPeer {
		senderName = callerPeer.Name
		senderConv = peerConversation(callerPeer.Name)
		sender = host.LiveSession{Name: callerPeer.Name, SessionID: senderConv}
	} else {
		var ok bool
		sender, ok = s.host.LiveSessionOf(from)
		if !ok || sender.Name == "" || (sender.Outside && (sender.Agent == schema.AgentCodex || sender.Agent == schema.AgentAgy)) {
			http.Error(w, "the claim has no live sender", http.StatusConflict)
			return
		}
		senderName = sender.Name
		senderConv = from
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout+5*time.Second)
	defer cancel()
	r = r.Clone(ctx)
	var row act.Record
	if input.Re == "" {
		sessions, err := s.claimSessions(ctx)
		if err != nil {
			actError(w, err)
			return
		}
		var targetPeer *peerEntry
		if !fromPeer && !claimPresent(sessions, target) {
			if p, ok := s.peers.get(target); ok {
				targetPeer = p
			}
		}
		if targetPeer != nil {
			if !targetPeer.Config.Inbox {
				writeStatusJSON(w, http.StatusForbidden, map[string]any{
					"code":  "inbox_disabled",
					"error": fmt.Sprintf("external agent %s has no inbox", targetPeer.Name),
				})
				return
			}
			row, err = s.db.CreateClaim(ctx, senderConv, senderName, targetPeer.Name, peerConversation(targetPeer.Name), input.Title(text), input)
			if err != nil {
				actError(w, err)
				return
			}
			mail := claimMail{
				ID:         row.ID,
				Subject:    row.Title,
				RawText:    text,
				Expects:    input.Expects,
				Due:        row.Due,
				PeerTarget: targetPeer.Name,
			}
			delivery := s.deliverClaimLetter(r, targetPeer.Name, params, mail, row.ClaimLetter(text, time.Now()), term)
			if delivery.status != http.StatusOK {
				if err := s.db.DeleteClaim(ctx, row.ID); err != nil {
					log.Printf("claim %s: rejected delivery cleanup: %v", row.ID, err)
				}
				copyClaimReply(w, delivery)
				return
			}
			claimReply(w, delivery, row)
			return
		}
		peer, err := claimRecipient(sessions, target)
		if err != nil {
			if fromPeer {
				if status, code, msg := s.checkPeerTarget(ctx, callerPeer, target); status != 0 {
					writeStatusJSON(w, status, map[string]any{"code": code, "error": msg})
					return
				}
			}
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if peer.SessionID == senderConv {
			http.Error(w, "a session sends no claim to itself", http.StatusBadRequest)
			return
		}
		if input.Due == nil {
			input.Due, err = s.claimDue(ctx, peer.notification())
			if err != nil {
				actError(w, err)
				return
			}
		}
		row, err = s.db.CreateClaim(ctx, senderConv, senderName, peer.Name, peer.SessionID, input.Title(text), input)
		if err != nil {
			actError(w, err)
			return
		}
		delivery := s.deliverClaimLetter(r, target, params, claimMail{ID: row.ID}, row.ClaimLetter(text, time.Now()), term)
		if delivery.status != http.StatusOK {
			if err := s.db.DeleteClaim(ctx, row.ID); err != nil {
				log.Printf("claim %s: rejected delivery cleanup: %v", row.ID, err)
			}
			copyClaimReply(w, delivery)
			return
		}
		claimReply(w, delivery, row)
		return
	}
	lease, err := s.db.LockClaim(ctx, input.Re)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer lease.Close(ctx)
	target, err = s.claimAnswerTarget(ctx, lease.Record, sender, target, input.Result(), fromPeer)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	targetConv := lease.Record.Conversation
	if input.Result() == "withdraw" {
		targetConv = lease.Record.PeerConversation
	}
	peerTarget, isPeerTarget := peerNameOfConversation(targetConv)
	if fromPeer && input.Result() != "withdraw" {
		// A claim addressed to the peer is permission to answer its sender
		// regardless of `to` rules or contact expiry; still verify the target
		// session is live and unambiguous.
		if status, code, msg := s.checkPeerSession(ctx, target); status != 0 {
			writeStatusJSON(w, status, map[string]any{"code": code, "error": msg})
			return
		}
	}
	if input.Result() == "withdraw" && !isPeerTarget {
		sessions, err := s.claimSessions(ctx)
		if err != nil {
			actError(w, err)
			return
		}
		// A recipient that is gone has nobody left to tell: the sender takes
		// its claim back all the same.
		if len(sessions) > 0 && !claimPresent(sessions, target) {
			if err := lease.FinishClaim(ctx, "withdraw", senderName); err != nil {
				actError(w, err)
				return
			}
			writeJSON(w, map[string]any{"ok": true, "detail": "the claim is withdrawn; " + target + " is gone, so no letter went", "claim": lease.Record})
			return
		}
	}
	replyMail := claimMail{
		ID:      lease.Record.ID,
		Subject: lease.Record.Title,
		RawText: text,
		Re:      lease.Record.ID,
		Outcome: input.Result(),
	}
	if isPeerTarget {
		replyMail.PeerTarget = peerTarget
		target = peerTarget
	}
	delivery := s.deliverClaimLetter(r, target, params, replyMail, lease.Record.Reply(input.Result(), text), term)
	if delivery.status != http.StatusOK {
		copyClaimReply(w, delivery)
		return
	}
	if err := lease.FinishClaim(ctx, input.Result(), senderName); err != nil {
		http.Error(w, "the claim reply was delivered but its mark was not saved; do not resend it blindly", http.StatusServiceUnavailable)
		return
	}
	claimReply(w, delivery, lease.Record)
}

func (s *Server) deliverClaimLetter(r *http.Request, target string, params map[string]any, mail claimMail, text string, term bool) *actionReply {
	clean := map[string]any{"text": text}
	for _, key := range []string{"from", "fromCodex"} {
		if value, ok := params[key]; ok {
			clean[key] = value
		}
	}
	raw, _ := json.Marshal(map[string]any{"kind": action.SessionLetter, "target": target, "params": clean})
	inner := r.Clone(context.WithValue(r.Context(), claimMail{}, mail))
	inner.Body = io.NopCloser(bytes.NewReader(raw))
	reply := &actionReply{header: make(http.Header)}
	s.runAction(reply, inner, term)
	return reply
}

func copyClaimReply(w http.ResponseWriter, reply *actionReply) {
	for key, values := range reply.header {
		w.Header()[key] = values
	}
	w.WriteHeader(reply.status)
	_, _ = w.Write(reply.Bytes())
}

func claimReply(w http.ResponseWriter, reply *actionReply, row act.Record) {
	var result map[string]any
	if err := json.Unmarshal(reply.Bytes(), &result); err != nil {
		historyError(w, err)
		return
	}
	result["claim"] = row
	writeJSON(w, result)
}

func (s *Server) claimDue(ctx context.Context, peer notify.Session) (*int, error) {
	values, err := s.sessionPolicy(ctx, peer)
	if err != nil {
		return nil, err
	}
	for _, value := range values {
		if value.Key != "claimDue" || value.Value == nil {
			continue
		}
		var n int
		switch v := value.Value.(type) {
		case int:
			n = v
		case float64:
			n = int(v)
		}
		if n >= 1 && n <= 1440 {
			return &n, nil
		}
	}
	return nil, nil
}

// claimAnswerTarget checks claim ownership by conversation or by matching
// session name within the same project (so restarts and conversions keep
// claim access without letting another project reuse the same session name).
// External peers match strictly by their peer conversation identifier.
func (s *Server) claimAnswerTarget(ctx context.Context, row act.Record, sender host.LiveSession, to, outcome string, fromPeer bool) (string, error) {
	if _, err := row.ClaimState(outcome); err != nil {
		return "", err
	}
	sideConv, sideSession, target, targetConv := row.PeerConversation, row.Peer, row.Session, row.Conversation
	if outcome == "withdraw" {
		sideConv, sideSession, target, targetConv = row.Conversation, row.Session, row.Peer, row.PeerConversation
	}
	mine := sender.SessionID == sideConv
	if !mine && !fromPeer && sideSession != "" && sender.MatchesName(sideSession) {
		same, err := s.sameConversationProject(ctx, sideConv, sender)
		if err != nil {
			return "", err
		}
		mine = same
	}
	if !mine {
		return "", fmt.Errorf("the claim %s is not yours to answer", row.ID)
	}
	if to != "" && to != target {
		if _, isPeerTarget := peerNameOfConversation(targetConv); isPeerTarget {
			return "", fmt.Errorf("claim %s needs to=%s", row.ID, target)
		}
		if s.host == nil {
			return "", fmt.Errorf("claim %s needs to=%s", row.ID, target)
		}
		if live, ok := s.host.LiveSession(target); !ok || !live.MatchesName(to) {
			return "", fmt.Errorf("claim %s needs to=%s", row.ID, target)
		}
	}
	return target, nil
}

func (s *Server) withdrawClaim(w http.ResponseWriter, r *http.Request, target string, params map[string]any) {
	id, _ := params["act"].(string)
	if !personrequest.ValidID(id) || len(params) != 1 {
		http.Error(w, "a withdrawal needs an act id", http.StatusBadRequest)
		return
	}
	if s.db == nil {
		http.Error(w, "claims need the database", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout+5*time.Second)
	defer cancel()
	lease, err := s.db.LockClaim(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer lease.Close(ctx)
	row := lease.Record
	if !row.Open() {
		http.Error(w, "the claim is closed", http.StatusConflict)
		return
	}
	hasLive := s.peerHasInbox(row.PeerConversation) || s.peerHasInbox(row.Conversation)
	if !hasLive && s.host != nil && s.exec != nil {
		if sessions, serr := s.claimSessions(ctx); serr == nil {
			_, peerOK := claimRecipient(sessions, row.Peer)
			_, senderOK := claimRecipient(sessions, row.Session)
			hasLive = peerOK == nil || senderOK == nil
		}
	}
	logTarget := target
	if logTarget == "" {
		logTarget = row.Session
	}
	r = r.Clone(ctx)
	journal, err := s.logActionAttempt(r, string(action.ActWithdraw), logTarget, map[string]any{"act": id})
	if err != nil {
		actError(w, err)
		return
	}
	if hasLive {
		err = lease.FinishClaim(ctx, "withdraw", "person")
	} else {
		err = lease.FinishClaimUndelivered(ctx, "withdraw", "person")
	}
	detail := "the claim is withdrawn"
	if !hasLive {
		detail = "the claim is withdrawn; no live session to deliver to"
	}
	outcome := store.ActionOutcome{Result: store.ActionOK, Detail: detail}
	if err != nil {
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
	}
	if saved := s.db.LogResult(ctx, journal, outcome); saved != nil {
		log.Printf("claim %s: withdrawal journal: %v", id, saved)
	}
	if err != nil {
		actError(w, err)
		return
	}
	if hasLive {
		s.claimPanelLetter(ctx, row, row.Peer, fmt.Sprintf("The person withdrew claim %s from %s.", id, row.Session), "withdraw-peer", 0)
		s.claimPanelLetter(ctx, row, row.Session, fmt.Sprintf("The person withdrew your claim %s to %s.", id, row.Peer), "withdraw-sender", 0)
		writeJSON(w, map[string]any{"ok": true, "logged": true, "detail": detail})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "logged": true, "undelivered": true, "detail": detail})
}

func (s *Server) claimPanelLetter(ctx context.Context, row act.Record, target, text, side string, rung int) {
	var peerRecipient string
	if name, ok := peerNameOfConversation(row.PeerConversation); ok && target == row.Peer {
		peerRecipient = name
	} else if name, ok := peerNameOfConversation(row.Conversation); ok && target == row.Session {
		peerRecipient = name
	}
	if peerRecipient != "" {
		if !s.peers.hasInbox(peerRecipient) {
			return
		}
		entry := store.PeerInboxEntry{
			Peer:      peerRecipient,
			From:      "panel",
			Subject:   row.Title,
			Text:      text,
			MessageID: row.ClaimMessageID(rung, side),
		}
		if side == "withdraw-peer" || side == "withdraw-sender" {
			entry.Re = row.ID
			entry.Outcome = "withdraw"
		} else if side == "closed-sender" {
			entry.Re = row.ID
			entry.Outcome = "cant"
		} else {
			entry.Claim = row.ID
			if side == "peer" {
				entry.Expects = row.Body.Expects
				entry.Due = row.Due
			}
		}
		if _, err := s.enqueuePeerMessage(ctx, entry); err != nil {
			log.Printf("claim %s: rung %d: peer %s: %v", row.ID, rung, peerRecipient, err)
		}
		return
	}
	sessions, err := s.claimSessions(ctx)
	if err != nil {
		log.Printf("claim %s: rung %d: %v", row.ID, rung, err)
		return
	}
	peer, err := claimRecipient(sessions, target)
	if err != nil {
		log.Printf("claim %s: rung %d: %v", row.ID, rung, err)
		return
	}
	mail := claimMail{ID: row.ID, Conversation: peer.SessionID, MessageID: row.ClaimMessageID(rung, side)}
	ctx = context.WithValue(ctx, claimMail{}, mail)
	ctx = context.WithValue(ctx, automaticActionKey{}, "panel claims")
	if err := s.automaticAction(ctx, string(action.SessionLetter), target, map[string]any{"text": text}); err != nil {
		log.Printf("claim %s: rung %d: %v", row.ID, rung, err)
	}
}

func (s *Server) runClaims(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var swept time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := s.pollClaims(ctx, now); err != nil {
				log.Printf("claims: %v", err)
			}
			if now.Sub(swept) >= time.Minute {
				swept = now
				if err := s.sweepOrphanClaims(ctx, now); err != nil {
					log.Printf("claims: %v", err)
				}
			}
		}
	}
}

// claimGoneAfter is how long a recipient may be neither live nor sleeping
// before its open claims are declined for it. A restart or a recovery brings a
// session back under its name in minutes, and the claim stays with it.
const claimGoneAfter = time.Hour

func claimClosedText(row act.Record) string {
	return fmt.Sprintf("The panel: claim %s to %s (%s) was declined: the recipient is closed and no answer will come.", row.ID, row.Peer, row.Title)
}

// declineClaimClosed marks an open claim declined by the panel because its
// recipient closed or disappeared, then tells the sender once. Committing
// before delivery releases the row lock and guarantees a racing close, sweep
// or answer cannot mail the sender twice.
func (s *Server) declineClaimClosed(ctx context.Context, id string) (act.Record, bool, error) {
	lease, err := s.db.LockClaim(ctx, id)
	if err != nil {
		return act.Record{}, false, err
	}
	defer lease.Close(ctx)
	if !lease.Record.Open() {
		return act.Record{}, false, nil
	}
	if err := lease.FinishClaim(ctx, "cant", "panel"); err != nil {
		return act.Record{}, false, err
	}
	row := lease.Record
	s.claimPanelLetter(ctx, row, row.Session, claimClosedText(row), "closed-sender", 0)
	return row, true, nil
}

// closedSessionTarget captures the session name and conversation that a
// permanent close or kill is about to end. A child close sets req.Conversation
// to req.Caller for executor validation, so the child's own conversation comes
// from the snapshot instead.
func (s *Server) closedSessionTarget(req action.Request) (name, conversation string) {
	name = req.Target
	if req.Caller == "" {
		conversation = req.Conversation
	}
	if s.host == nil {
		return name, conversation
	}
	if conversation != "" {
		if live, ok := s.host.LiveSessionOf(conversation); ok {
			if live.Name != "" {
				name = live.Name
			}
			return name, conversation
		}
	}
	if name != "" {
		if live, ok := s.host.LiveSession(name); ok {
			return live.Name, live.SessionID
		}
	}
	return name, conversation
}

// declineClosedSessionClaims immediately declines every open incoming claim to
// a session the panel just closed or killed, and tells each sender. Callers
// must not hold pauseMu: notifying a sleeping sender wakes it through pausedAction.
func (s *Server) declineClosedSessionClaims(ctx context.Context, name, conversation string) {
	if s.db == nil || (name == "" && conversation == "") {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execTimeout)
	defer cancel()
	peerName := name
	// When another live or sleeping session already runs under the same name
	// (such as a replacement after a conversion), match only the closed
	// conversation so the replacement keeps its inherited claims.
	if peerName != "" && conversation != "" {
		if sessions, err := s.claimSessions(ctx); err == nil {
			for _, row := range sessions {
				if row.MatchesName(peerName) && row.SessionID != "" && row.SessionID != conversation {
					peerName = ""
					break
				}
			}
		}
	}
	rows, err := s.db.OpenClaimsForPeer(ctx, peerName, conversation)
	if err != nil {
		log.Printf("claims on close of %s: %v", name, err)
		return
	}
	for _, row := range rows {
		if _, isPeer := peerNameOfConversation(row.PeerConversation); isPeer {
			continue
		}
		declined, changed, err := s.declineClaimClosed(ctx, row.ID)
		if err != nil {
			log.Printf("claim %s: decline on close: %v", row.ID, err)
			continue
		}
		if changed {
			log.Printf("claim %s: declined, %s was closed", declined.ID, declined.Peer)
		}
	}
}

// sweepOrphanClaims declines the open claims whose recipient has been gone for
// claimGoneAfter: a closed session answers nothing, and its claims would keep
// its sender waiting for good. An empty snapshot tells nothing about anyone and
// is skipped.
func (s *Server) sweepOrphanClaims(ctx context.Context, now time.Time) error {
	sessions, err := s.claimSessions(ctx)
	if err != nil || len(sessions) == 0 {
		return err
	}
	rows, err := s.db.AllOpenClaims(ctx)
	if err != nil {
		return err
	}
	return s.declineOrphanClaims(ctx, sessions, rows, now)
}

// declineOrphanClaims records when open claims' recipients were last seen live
// or sleeping in the database and declines those missing for claimGoneAfter.
// A recipient back under its name within the hour refreshes its seen time and
// keeps its claims.
func (s *Server) declineOrphanClaims(ctx context.Context, sessions []claimSession, rows []act.Record, now time.Time) error {
	var seen []string
	var expired []act.Record
	for _, row := range rows {
		if s.peerHasInbox(row.PeerConversation) {
			continue
		}
		if claimPresent(sessions, row.Peer) {
			seen = append(seen, row.ID)
			continue
		}
		lastSeen := row.Created
		if row.PeerSeen != nil {
			lastSeen = *row.PeerSeen
		}
		if now.Sub(lastSeen) >= claimGoneAfter {
			expired = append(expired, row)
		}
	}
	if err := s.db.TouchClaimPeers(ctx, seen, now); err != nil {
		return err
	}
	for _, row := range expired {
		declined, changed, err := s.declineClaimClosed(ctx, row.ID)
		if err != nil {
			log.Printf("claim %s: %v", row.ID, err)
			continue
		}
		if changed {
			log.Printf("claim %s: declined, %s is gone", declined.ID, declined.Peer)
		}
	}
	return nil
}

func claimPresent(rows []claimSession, name string) bool {
	for _, row := range rows {
		if row.MatchesName(name) {
			return true
		}
	}
	return false
}

func (s *Server) pollClaims(ctx context.Context, now time.Time) error {
	rows, err := s.db.DueClaims(ctx, now)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := s.pollClaim(ctx, row.ID, now); err != nil {
			log.Printf("claim %s: %v", row.ID, err)
		}
	}
	return nil
}

func (s *Server) claimPeer(ctx context.Context, row act.Record) (claimSession, error) {
	if _, ok := peerNameOfConversation(row.PeerConversation); ok {
		return claimSession{LiveSession: host.LiveSession{Name: row.Peer, SessionID: row.PeerConversation}}, nil
	}
	sessions, err := s.claimSessions(ctx)
	if err != nil {
		return claimSession{}, err
	}
	if peer, err := claimRecipient(sessions, row.Peer); err == nil {
		return peer, nil
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return claimSession{}, err
	}
	saved, err := s.db.LivingConversation(ctx, hostID, row.PeerConversation)
	if err != nil {
		return claimSession{}, err
	}
	peer := claimSession{LiveSession: host.LiveSession{Name: row.Peer, SessionID: row.PeerConversation}}
	if saved != nil {
		peer.CWD, peer.ConfigDir, peer.Profile = saved.CWD, saved.ConfigDir, saved.Contour
	}
	return peer, nil
}

func (s *Server) pollClaim(ctx context.Context, id string, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	for {
		lease, err := s.db.LockClaim(ctx, id)
		if err != nil {
			return err
		}
		row := lease.Record
		if !row.Open() || row.Due == nil || row.Rung == 3 || now.Before(*row.Due) {
			lease.Close(ctx)
			return nil
		}
		peer, err := s.claimPeer(ctx, row)
		if err != nil {
			lease.Close(ctx)
			return err
		}
		on, wait := s.parentQuestionPolicy(ctx, peer.notification())
		next := row.Rung + 1
		at := row.Due.Add(time.Duration(row.Rung) * wait)
		if now.Before(at) {
			lease.Close(ctx)
			return nil
		}
		var opening *action.Opening
		if _, isPeer := peerNameOfConversation(row.PeerConversation); !isPeer && next == 2 && on && s.exec != nil {
			opening, err = s.exec.Opening(ctx, peer.Name, peer.SessionID)
			if err != nil {
				log.Printf("claim %s: rung 2: opening: %v", id, err)
			}
			if opening != nil && !opening.Letters {
				opening = nil
			}
		}
		if next == 2 && opening == nil {
			next = 3
		}
		if err := lease.AdvanceClaim(ctx, next, now); err != nil {
			lease.Close(ctx)
			return err
		}
		lease.Close(ctx)
		// Closure wins over any delivery still waiting after the persisted advance.
		delivery, err := s.db.LockClaim(ctx, id)
		if err != nil {
			return err
		}
		if !delivery.Record.Open() {
			delivery.Close(ctx)
			return nil
		}
		if row.Rung == 0 {
			s.claimPanelLetter(ctx, row, row.Peer, fmt.Sprintf("The panel: claim %s from %s is due — expects %s. Answer with send_to_session re=%s.", id, row.Session, row.Expectation(), id), "peer", 1)
		} else if row.Rung == 1 {
			parent, told := "", "now"
			overdue := act.ClaimElapsed(now.Sub(*row.Due))
			if opening != nil {
				parent = "The parent " + opening.Name + " was told. "
				if remaining := row.Due.Add(2 * wait).Sub(now); remaining > 0 {
					told = fmt.Sprintf("in %d min", act.ClaimMinutes(remaining))
				}
				s.claimPanelLetter(ctx, row, opening.Name, fmt.Sprintf("The panel: your session %s has not answered claim %s from %s (%s), due %d min ago. Nudge it, or answer %s yourself.", row.Peer, id, row.Session, row.Title, overdue, row.Session), "parent", 2)
			}
			s.claimPanelLetter(ctx, row, row.Session, fmt.Sprintf("The panel: claim %s to %s is overdue for %d min; no answer yet. %sThe person is told %s.", id, row.Peer, overdue, parent, told), "sender", 2)
		}
		if next == 3 && s.push != nil {
			s.push.Send(notify.Message{Kind: notify.KindClaim, Tag: "claim:" + id, Severity: notify.Warning,
				Title: row.Peer + " owes a claim", Body: fmt.Sprintf("%s has not answered %s's claim for %d min: %s", row.Peer, row.Session, act.ClaimElapsed(now.Sub(*row.Due)), row.Title), Session: row.Peer})
		}
		delivery.Close(ctx)
	}
}
