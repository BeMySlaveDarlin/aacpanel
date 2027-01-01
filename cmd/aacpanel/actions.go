package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/auth"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/host"
	"aacpanel/internal/plugin"
	"aacpanel/internal/schema"
	"aacpanel/internal/session"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func (s *Server) apiActions(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		http.Error(w, "the log is off: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	list, err := s.db.Actions(r.Context(), store.ActionsReq{
		Limit:  intParam(r, "limit", 50),
		Before: int64(intParam(r, "before", 0)),
		Result: r.URL.Query().Get("result"),
	})
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, map[string]any{"actions": list})
}

// apiRunAction runs actions on a listener; with term off, the actions on the
// terminals of the panel are not there, as the terminal itself is not. A
// command of a chain is: it runs in a terminal nobody types into, and its text
// is the one the act keeps.
func (s *Server) apiRunAction(term bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.runAction(w, r, term) }
}

// agentOutOfReach refuses an action aimed at a codex or Gemini session the
// panel found by its process alone — outside any daemon or holder the panel
// controls: the panel reads its conversation and cannot act on it. Empty for
// any other target.
func (s *Server) agentOutOfReach(target string) string {
	if s.host == nil || target == "" {
		return ""
	}
	live, ok := s.host.LiveSession(target)
	if !ok || !live.Outside {
		return ""
	}
	switch live.Agent {
	case schema.AgentCodex:
		return fmt.Sprintf("%s is a codex running on its own, with no daemon the panel is a client of: "+
			"the panel reads its conversation and cannot act on it", target)
	case schema.AgentAgy:
		return fmt.Sprintf("%s is a Gemini session running outside the panel, with no holder the panel controls: "+
			"the panel reads its conversation and cannot act on it", target)
	default:
		return ""
	}
}

func (s *Server) runAction(w http.ResponseWriter, r *http.Request, term bool) {
	var body struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	}
	counted := &countingReader{from: http.MaxBytesReader(w, r.Body, uploadBodyMax)}
	if err := json.NewDecoder(counted).Decode(&body); err != nil {
		http.Error(w, "the request was not parsed", http.StatusBadRequest)
		return
	}
	if body.Kind != string(action.SessionFile) && counted.read > actionBodyMax {
		http.Error(w, "the request without a file is longer than allowed", http.StatusRequestEntityTooLarge)
		return
	}
	_, actParam := body.Params["act"]
	if s.host != nil && !(actParam && (body.Kind == string(action.SessionSend) || body.Kind == string(action.SecretPut))) {
		if live, ok := s.host.LiveSession(body.Target); ok && live.Transport == "bg" &&
			(strings.HasPrefix(body.Kind, "session.") || strings.HasPrefix(body.Kind, "window.") || body.Kind == string(action.SecretPut) || body.Kind == string(action.TaskStop) || body.Kind == string(action.AgentStop)) &&
			body.Kind != string(action.SessionBGAttach) && body.Kind != string(action.SessionBGStop) && body.Kind != string(action.SessionBGAdopt) {
			http.Error(w, "Claude Code background sessions accept no panel input: open an attachment terminal, stop, or move to the panel", http.StatusConflict)
			return
		}
	}
	if body.Kind == string(action.SessionLetter) {
		if _, report := body.Params["report"]; report {
			s.helperReport(w, r, body.Params)
			return
		}
	}

	if body.Kind == string(action.SessionLetter) && claimParams(body.Params) {
		s.sendClaim(w, r, body.Target, body.Params, term)
		return
	}
	if body.Kind == string(action.ActWithdraw) {
		s.withdrawClaim(w, r, body.Target, body.Params)
		return
	}
	if body.Kind == string(action.ProjectPause) {
		s.pauseProject(w, r, body.Params)
		return
	}
	if body.Kind == string(action.SessionPrepareCancel) {
		s.cancelPreparation(w, r, body.Target, body.Params)
		return
	}
	if body.Kind == string(action.HostShutdown) {
		s.hostShutdown(w, r, body.Params)
		return
	}
	if body.Kind == string(action.SessionLetter) {
		if mail, ok := r.Context().Value(claimMail{}).(claimMail); ok && mail.PeerTarget != "" {
			if peer, ok := s.peers.get(mail.PeerTarget); ok {
				s.deliverToPeerInbox(w, r, peer, body.Params)
				return
			}
			writeStatusJSON(w, http.StatusNotFound, map[string]any{
				"code":  action.SessionNotFound,
				"error": fmt.Sprintf("external peer %s is not configured", mail.PeerTarget),
			})
			return
		}
	}
	if s.pausedAction(w, r, term, body.Kind, body.Target, body.Params) {
		return
	}
	if body.Kind == string(action.SessionLetter) && r.Context().Value(peerKey{}) == nil {
		if peer, ok := s.peers.get(body.Target); ok {
			hasSession := false
			if s.host != nil {
				hasSession = len(s.host.SessionsNamed(body.Target)) > 0
			}
			if !hasSession {
				s.deliverToPeerInbox(w, r, peer, body.Params)
				return
			}
		}
	}
	if body.Kind == string(action.SessionRestart) && body.Params["prepare"] != nil {
		s.prepareRestart(w, r, body.Target, body.Params)
		return
	}
	if body.Kind == string(action.SessionFinalize) {
		s.prepareSession(w, r, action.SessionFinalize, body.Target, body.Params)
		return
	}
	if body.Kind == string(action.SessionReset) {
		prepare := true
		if raw, present := body.Params["prepare"]; present {
			ok := false
			prepare, ok = raw.(bool)
			if !ok {
				http.Error(w, "a context reset needs a boolean prepare option", http.StatusBadRequest)
				return
			}
		}
		if prepare {
			if body.Params["clean"] == true || body.Params["resume"] == true || body.Params["intent"] != nil {
				http.Error(w, "a prepared context reset cannot also be clean, resume or supply an intent", http.StatusBadRequest)
				return
			}
			s.prepareSession(w, r, action.SessionReset, body.Target, body.Params)
			return
		}
	}
	if body.Kind == string(action.SessionConvert) {
		s.prepareConvert(w, r, body.Target, body.Params)
		return
	}
	if body.Kind == string(action.SessionClose) && body.Params["prepare"] != nil {
		prepare, ok := body.Params["prepare"].(bool)
		if !ok || body.Params["caller"] != nil || body.Params["sleeping"] != nil {
			http.Error(w, "a prepared close needs a boolean prepare and no caller or sleep", http.StatusBadRequest)
			return
		}
		if prepare && s.prepareSession(w, r, action.SessionClose, body.Target, body.Params) {
			return
		}
	}
	var moveCaller, moveChildConv string
	if body.Kind == string(action.SessionMove) {
		if s.db == nil || s.host == nil || s.exec == nil {
			http.Error(w, "moving a session is unavailable", http.StatusServiceUnavailable)
			return
		}
		var status int
		var err error
		moveCaller, moveChildConv, status, err = s.checkMoveCaller(r.Context(), body.Target, body.Params)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
	}
	clearCmd := body.Kind == string(action.SessionCommand) && body.Params["command"] == "clear"
	if body.Kind == string(action.SessionRestart) || body.Kind == string(action.SessionReset) || body.Kind == string(action.SessionMove) || clearCmd {
		s.pauseMu.Lock()
		defer s.pauseMu.Unlock()
	}
	if body.Kind == string(action.ProjectMove) {
		s.runProjectMove(w, r, body.Target, body.Params)
		return
	}
	req := action.Request{Kind: action.Kind(body.Kind), Target: body.Target}
	if req.Kind == action.TermPeek {
		http.Error(w, "only the panel captures chain terminals", http.StatusForbidden)
		return
	}
	// A home of an account goes with its entry of the map, which a press here
	// would not make.
	if action.AccountKind(req.Kind) {
		http.Error(w, "only the map makes, reads, guards and signs in the homes of accounts", http.StatusForbidden)
		return
	}
	if req.Kind == action.ActRun || req.Kind == action.ActStop {
		s.runChainAction(w, r, req.Kind, req.Target, body.Params)
		return
	}
	// Cancel reads and closes a chain's terminals and starts none, so it is
	// served wherever Can't is: the person ends a chain from any listener
	// that answers it, a running command included.
	if req.Kind == action.ActCancel {
		s.chainHumanAction(w, r, req.Kind, req.Target, body.Params, func(out http.ResponseWriter) { s.cancelChain(out, r, req.Target, body.Params) })
		return
	}
	var actAnswer *actReply
	secretActs := false
	secretLive := true
	if req.Kind == action.SessionSend && actParam {
		var err error
		actAnswer, err = s.prepareActAnswer(r, body.Params)
		if err != nil {
			actError(w, err)
			return
		}
		defer actAnswer.close()
		if actAnswer.lease.Record.Chain() {
			s.chainHumanAction(w, r, req.Kind, req.Target, body.Params, func(out http.ResponseWriter) { s.answerChain(out, r, actAnswer, body.Params) })
			return
		}
		if err := actAnswer.lease.Record.ValidateAnswer(actAnswer.answer, actAnswer.note); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		row := actAnswer.lease.Record
		live, hasLive := s.actLiveSession(actAnswer.ctx, row)
		if !hasLive {
			// Without a live session to receive the reply, the person still
			// settles the open act and marks it undelivered in the database.
			logTarget := req.Target
			if logTarget == "" {
				logTarget = row.Session
			}
			journalID, err := s.logActionAttempt(r, body.Kind, logTarget, map[string]any{"act": row.ID, "answer": actAnswer.answer, "undelivered": true})
			logged := err == nil
			if err != nil {
				log.Printf("action log: %v", err)
			}
			if err := actAnswer.lease.FinishUndelivered(actAnswer.ctx, actAnswer.answer, actAnswer.note); err != nil {
				if logged {
					_ = s.db.LogResult(actAnswer.ctx, journalID, store.ActionOutcome{Result: store.ActionFailed, Error: err.Error()})
				}
				actError(w, err)
				return
			}
			detail := "the act was closed; no live session to deliver to"
			if logged {
				if err := s.db.LogResult(actAnswer.ctx, journalID, store.ActionOutcome{Result: store.ActionOK, Detail: detail}); err != nil {
					log.Printf("action log, outcome: %v", err)
				}
			}
			writeJSON(w, map[string]any{"ok": true, "logged": logged, "undelivered": true, "detail": detail})
			return
		}
		req.Target, body.Target = live.Name, live.Name
		body.Params["text"] = row.Reply(actAnswer.answer, actAnswer.note)
		body.Params["messageId"] = act.MessageID(row.ID)
	}
	if req.Kind == action.SessionFreeze || req.Kind == action.SessionThaw {
		if internal, _ := r.Context().Value(sleepActionKey{}).(bool); !internal {
			http.Error(w, "only the panel's sleeper freezes or thaws sessions", http.StatusForbidden)
			return
		}
		req.Conversation, _ = body.Params["conversation"].(string)
	}
	if internal, _ := r.Context().Value(sleepActionKey{}).(bool); internal && body.Params["sleeping"] == true {
		req.Sleeping = true
		req.Conversation, _ = body.Params["conversation"].(string)
	}
	if req.Kind == action.SessionReady {
		s.sessionReady(w, r, body.Target, body.Params)
		return
	}
	if action.RecordOnly(req.Kind) {
		s.recordWork(w, r, req.Kind, req.Target, body.Params)
		return
	}
	if s.exec == nil {
		http.Error(w, "the executor is not configured: actions are unavailable", http.StatusServiceUnavailable)
		return
	}

	if (action.TermKind(req.Kind) || req.Kind == action.SessionBGAttach) && !term {
		http.Error(w, "the terminals are not served on this listener", http.StatusNotFound)
		return
	}
	if req.Kind == action.SessionClose || req.Kind == action.SessionAnswer {
		if caller, present := body.Params["caller"]; present {
			var ok bool
			req.Caller, ok = caller.(string)
			if !ok || req.Caller == "" || body.Target == "" {
				http.Error(w, "a child action needs a caller conversation and a target name", http.StatusBadRequest)
				return
			}
			req.Conversation = req.Caller
		}
	}
	if req.Kind == action.SessionClose || req.Kind == action.SessionKill {
		name, conversation, err := s.closeTarget(body.Target, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Target, body.Target, req.Conversation = name, name, conversation
		if req.Caller != "" {
			// An executor that does not know Caller must refuse, not silently
			// close an arbitrary name. It sees a conversation mismatch; one
			// that checks ownership replaces it with the child's conversation.
			req.Conversation = req.Caller
		}
	}
	outsideAgy := false
	if req.Kind == action.SessionClose && req.Caller == "" && req.Conversation == "" && !req.Sleeping && body.Params["prepare"] == nil && s.host != nil {
		if live, ok := s.host.LiveSession(req.Target); ok && live.Outside && live.Agent == schema.AgentAgy && live.SessionID != "" {
			req.Target, body.Target = live.Name, live.Name
			req.Conversation = live.SessionID
			req.Agent = action.ResumeAgy
			outsideAgy = true
		}
	}
	if !outsideAgy && actAnswer == nil && !(req.Kind == action.SecretPut && actParam) {
		if why := s.agentOutOfReach(req.Target); why != "" && !req.Sleeping {
			http.Error(w, why, http.StatusConflict)
			return
		}
	}

	var origin resumeOrigin
	var parentNote string
	var waking *store.LivingSession
	if saved, ok := r.Context().Value(sleepResumeKey{}).(store.LivingSession); ok {
		waking = &saved
	}
	// A thread of codex is resumed in the daemon of its home, which knows where
	// it ran. A former project directory supplies only a replacement cwd;
	// the thread keeps its own launch settings and the contour of its home.
	isCodexResume := req.Kind == action.SessionResume && body.Params["agent"] == action.ResumeCodex
	agyResume := req.Kind == action.SessionResume && body.Params["agent"] == action.ResumeAgy
	var codexFound codexResume
	codexStartTarget := ""
	if isCodexResume {
		if err := s.serves(schema.AgentCodex); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Agent = action.ResumeCodex
		req.Resume, _ = body.Params["session"].(string)
		req.Contour, _ = body.Params["contour"].(string)
		codexStartTarget = body.Target
		var err error
		codexFound, err = s.codexResumeProject(r.Context(), req.Resume, req.Contour)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		req.ResumeAt, req.Account = codexFound.at, codexFound.account
		if codexFound.name != "" {
			req.Target = codexFound.name
		}
		parent, why, err := s.archivedParent(r.Context(), req.Resume)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		req.Parent, parentNote = parent, why
	} else if req.Kind == action.SessionResume {
		if agyResume {
			req.Agent = action.ResumeAgy
		} else if _, named := body.Params["agent"]; named {
			// Any other conversation a resume goes on is claude's, whatever the
			// project starts now: an agent named for it is refused before the
			// archive is asked, rather than dropped without a word.
			http.Error(w, "a resume goes on with a conversation of claude, with a thread of codex as agent "+
				action.ResumeCodex+", or with a Gemini conversation as agent "+action.ResumeAgy+": no other agent",
				http.StatusBadRequest)
			return
		}
		var err error
		origin, err = s.resumeConversation(r.Context(), req.Agent, body.Target, body.Params, waking)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errResumeUnavailable) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		if origin.subagent {
			http.Error(w, (&agy.SubagentError{
				Conversation: origin.sessionID,
				AgentName:    origin.subagentName,
				Root:         origin.subagentOf,
			}).Error(), http.StatusBadRequest)
			return
		}
		if !agyResume && origin.agent == schema.AgentCodex {
			http.Error(w, fmt.Sprintf("conversation %s is a Codex thread: resume Codex threads with agent %s", origin.sessionID, action.ResumeCodex), http.StatusBadRequest)
			return
		}
		if !agyResume && origin.agent == schema.AgentAgy {
			agyResume = true
			req.Agent = action.ResumeAgy
		}
		// A conversation that lives is written to, not resumed: a second
		// process on it would write into the same transcript.
		if s.host != nil {
			if live, ok := s.host.LiveSessionOf(origin.sessionID); ok {
				http.Error(w, fmt.Sprintf("conversation %s runs in live session %s: write to that session instead of "+
					"resuming it", origin.sessionID, live.Name), http.StatusConflict)
				return
			}
		}
		req.Resume = origin.sessionID
		if origin.cwd != "" {
			req.Target = filepath.Base(strings.TrimRight(origin.cwd, "/"))
		}
	}

	params := body.Params
	if outsideAgy {
		params = map[string]any{"conversation": req.Conversation, "outside": true}
	}
	if isCodexResume {
		params = map[string]any{"agent": req.Agent, "contour": req.Contour, "session": req.Resume}
		if req.Parent != "" {
			params["parent"] = req.Parent
		}
		if automatic, _ := r.Context().Value(automaticActionKey{}).(string); automatic != "" {
			startName := codexStartTarget
			if startName == "" && req.Resume != "" {
				startName = action.CodexSessionName(req.Resume)
			}
			gone, err := s.codexStartOver(r.Context(), startName, req.Contour, codexFound.profile, codexFound.projectName, &req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			noteGone(params, gone)
			if req.Codex != nil {
				params["codex"] = req.Codex
			}
		}
		if req.Account != nil {
			params["account"] = req.Account.Name
		}
	}
	if req.Kind == action.SessionAnswer {
		answer, err := answerFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Answer = answer
		params = map[string]any{"ask": answer.AskID, "picks": answer.Picks}
		if lens := textLens(answer.Texts); len(lens) > 0 {
			params["chars"] = lens
		}
		if lens := textLens(answer.Notes); len(lens) > 0 {
			params["noteChars"] = lens
		}
	}
	if req.Kind == action.SessionDismiss {
		answer, err := dismissFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Answer = answer
		params = map[string]any{"ask": answer.AskID}
	}
	if req.Kind == action.SessionPermit {
		permit, err := permitFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Permit = permit
		params = map[string]any{"option": permit.Option, "dialog": permit.Fingerprint}
	}
	if req.Kind == action.TaskStop || req.Kind == action.AgentStop || req.Kind == action.ObserverStop ||
		req.Kind == action.AlarmCancel {
		work, err := workFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Work = work
		params = map[string]any{"work": work.ID}
		if req.Sleeping {
			params["sleeping"], params["conversation"] = true, req.Conversation
		}
		if work.Line != "" {
			params["line"] = work.Line
		}
	}
	if req.Kind == action.SessionSend {
		if voice, _ := r.Context().Value(voiceKey{}).(bool); voice {
			req.Origin = action.OriginVoice
		}
		text, _ := body.Params["text"].(string)
		req.Text = text
		params = map[string]any{"chars": len([]rune(text))}
		if id, _ := body.Params["messageId"].(string); id != "" {
			req.MessageID = id
			params["message"] = id
		}
		if asked, _ := body.Params["asked"].(string); asked != "" {
			req.Asked = asked
			params["asked"] = asked
		}
	}
	// A shell command is kept out of the journal as a message is: it is part
	// of the conversation, where the transcript holds it, and a line like
	// "TOKEN=… deploy" would otherwise settle in the log of actions.
	if req.Kind == action.SessionShell {
		text, _ := body.Params["text"].(string)
		req.Text = text
		params = map[string]any{"chars": len([]rune(text))}
		if id, _ := body.Params["messageId"].(string); id != "" {
			req.MessageID = id
			params["message"] = id
		}
	}
	// A session writing to another names its own conversation: the executor
	// finds the sender by it and sends the letter from that session. A thread
	// of codex names itself and where it runs.
	if req.Kind == action.SessionLetter {
		text, _ := body.Params["text"].(string)
		from, _ := body.Params["from"].(string)
		req.Text, req.From = text, from
		params = map[string]any{"chars": len([]rune(text)), "from": from}
		if peer, ok := r.Context().Value(peerKey{}).(*peerEntry); ok && peer != nil {
			req.Origin = action.OriginPeer
			req.FromPeer = &action.PeerSender{
				Name:  peer.Name,
				About: peer.Config.About,
				Inbox: peer.Config.Inbox,
			}
			req.From = ""
			params["from"] = peerConversation(peer.Name)
			params["peer"] = peer.Name
		}
		if mail, ok := r.Context().Value(claimMail{}).(claimMail); ok {
			req.Claim, req.Conversation, req.MessageID = mail.ID, mail.Conversation, mail.MessageID
			params["claim"], params["conversation"], params["message"] = mail.ID, mail.Conversation, mail.MessageID
		}
		if report, ok := r.Context().Value(helperReportKey{}).(action.HelperReport); ok {
			req.Report, req.Conversation = &report, report.Parent
			params = map[string]any{"chars": len([]rune(text)), "report": report}
		}
		if sender, ok := body.Params["fromCodex"].(map[string]any); ok {
			home, _ := sender["home"].(string)
			dir, _ := sender["dir"].(string)
			req.FromCodex = &action.CodexSender{Home: home, Dir: dir}
			params["fromCodex"] = map[string]any{"home": home, "dir": dir}
		}
	}
	// The notepad of a secret reaches the executor and nothing else: the
	// journal keeps its name and length, the way a message is kept.
	if req.Kind == action.SecretPut {
		name, _ := body.Params["name"].(string)
		text, _ := body.Params["text"].(string)
		req.Secret = &action.Secret{Name: name, Text: text}
		if s.db != nil {
			open, err := s.db.OpenSecretActs(r.Context(), name)
			if err != nil {
				actError(w, err)
				return
			}
			secretActs = len(open) > 0
		}
		if _, present := body.Params["act"]; present {
			var err error
			actAnswer, err = s.prepareActAnswer(r, body.Params)
			if err != nil {
				actError(w, err)
				return
			}
			defer actAnswer.close()
			row := actAnswer.lease.Record
			if row.Kind != "secret" || row.Body.Name != name {
				http.Error(w, "the act asks for another secret", http.StatusBadRequest)
				return
			}
			if live, hasLive := s.actLiveSession(actAnswer.ctx, row); hasLive {
				req.Target, body.Target = live.Name, live.Name
				secretLive = true
			} else {
				secretLive = false
				if req.Target == "" {
					req.Target, body.Target = row.Session, row.Session
				}
			}
			req.Secret.Act = row.ID
			secretActs = true
		}
		params = map[string]any{"name": name, "chars": len([]rune(text))}
	}
	if req.Kind == action.SecretDrop {
		params = map[string]any{}
	}
	if req.Kind == action.PluginAction {
		var ok bool
		params, ok = s.preparePluginAction(w, r, &req, body.Params)
		if !ok {
			return
		}
	}
	if req.Kind == action.SessionBackground {
		req.Use, _ = body.Params["use"].(string)
		params = map[string]any{"use": req.Use}
		if req.Use == "" {
			params = map[string]any{"all": true}
		}
	}
	if req.Kind == action.SessionUnqueue {
		id, _ := body.Params["messageId"].(string)
		req.MessageID = id
		params = map[string]any{"message": id}
	}
	if req.Kind == action.SessionFile {
		files, err := filesFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		caption, _ := body.Params["text"].(string)
		req.Files, req.Text = files, caption
		names := make([]string, 0, len(files))
		bytes := 0
		for _, f := range files {
			names = append(names, f.Name)
			bytes += len(f.Data)
		}
		params = map[string]any{"files": names, "bytes": bytes, "chars": len([]rune(caption))}
	}
	if req.Kind == action.SessionCommand {
		cmd, logged, err := commandFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Command, params = cmd, logged
	}
	if req.Kind == action.SessionSet {
		set := &action.Setting{}
		set.Model, _ = body.Params["model"].(string)
		set.Effort, _ = body.Params["effort"].(string)
		set.Mode, _ = body.Params["mode"].(string)
		set.Scope, _ = body.Params["scope"].(string)
		if plan, ok := body.Params["plan"].(bool); ok {
			set.Plan = &plan
		}
		req.Setting = set
		params = map[string]any{}
		for key, v := range map[string]string{"model": set.Model, "effort": set.Effort, "mode": set.Mode, "scope": set.Scope} {
			if v != "" {
				params[key] = v
			}
		}
		if set.Plan != nil {
			params["plan"] = *set.Plan
		}
	}
	if req.Kind == action.SessionRename {
		req.Rename, _ = body.Params["name"].(string)
		params = map[string]any{"name": req.Rename}
	}
	if req.Kind == action.SessionIntent {
		req.Intents = map[string]string{}
		params = map[string]any{}
		for key, value := range body.Params {
			text, ok := value.(string)
			if !ok {
				http.Error(w, "the session message did not arrive as text", http.StatusBadRequest)
				return
			}
			req.Intents[key], params[key] = text, text
		}
	}
	if req.Kind == action.SessionPin {
		on, ok := body.Params["on"].(bool)
		if !ok {
			http.Error(w, "the pin did not arrive as on or off", http.StatusBadRequest)
			return
		}
		name, err := s.pinTarget(req.Target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Target, body.Target, req.Pin = name, name, &on
		params = map[string]any{"on": on}
	}
	if req.Kind == action.SessionRole {
		text, ok := body.Params["role"].(string)
		if !ok {
			http.Error(w, "the role did not arrive as text: an empty one clears it", http.StatusBadRequest)
			return
		}
		req.Role, params = &text, map[string]any{"role": text}
	}
	if req.Kind == action.SessionChecklist {
		edit, logged, err := checklistEditFromParams(body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.ChecklistEdit, params = edit, logged
	}
	if req.Kind == action.SessionRemote {
		if on, ok := body.Params["on"].(bool); ok {
			req.Remote = &on
			params = map[string]any{"on": on}
		}
	}
	if req.Kind == action.SessionMcp {
		change := &action.McpChange{}
		change.Server, _ = body.Params["server"].(string)
		change.Do, _ = body.Params["do"].(string)
		req.Mcp = change
		params = map[string]any{"server": change.Server, "do": change.Do}
	}
	// The service validates live links and prevents cycles; the executor
	// records the parent by name without deciding placement.
	if req.Kind == action.SessionParent {
		parent, err := s.standUnder(body.Target, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Parent, params = parent, map[string]any{"parent": parent}
	}
	// The journal names the session the target is taken from under: the
	// snapshot knows it now, and the executor is told nothing but the target.
	if req.Kind == action.SessionDetach {
		parent, err := s.standAlone(body.Target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		params = map[string]any{"from": parent}
	}
	// A session opening another names the directory, and a name only if it
	// wants one of its own: the project is the one of the map the directory
	// belongs to, and the session is named after it unless a name is given.
	// The answer names the contour, the account the new session spends. It
	// names itself as well, as the parent the new session is shown under while
	// the two are of one project.
	//
	// A session resuming a conversation names the parent the same way, and
	// the name it comes back under: its own, or else the one it ran under —
	// the Resume of the screens names none and comes back under that one too,
	// with the role the name has, and a taken name gives a free one after it.
	// The directory, where it names one, is only checked against the project
	// the conversation ran in. Either may give the session a role, kept under
	// the name it comes up under, as set by the session that asked.
	//
	// New may name the agent to start for this once, over the project's own:
	// the agent is a key of the launch, so the rest of the launch stays the
	// map's and each agent reads only its own keys from it.
	var contour string
	// opened is the project of the map a session.open or a session.resume
	// starts in, which an automatic resume lays the kept account over.
	var opened mapProject
	if isCodexResume {
		contour = req.Contour
	} else if req.Kind == action.SessionOpen || req.Kind == action.SessionResume {
		var agent string
		if req.Kind == action.SessionOpen {
			var err error
			agent, err = agentFromParams(body.Params)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		} else if agyResume {
			agent = schema.AgentAgy
		} else {
			agent = schema.AgentClaude
		}
		dir, err := openDir(req.Kind, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		parent, err := parentFromParams(req.Kind, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Kind == action.SessionResume && parent == "" {
			parent, parentNote, err = s.archivedParent(r.Context(), req.Resume)
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		name, err := resumeName(req.Kind, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		givenRole, err := roleFromParams(req.Kind, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		opener := parent
		if parent != "" && waking == nil {
			// Waking keeps the saved parent even when that session is no
			// longer live or sleeping.
			parent = s.openedUnder(r.Context(), parent)
		}
		var want *action.Project
		var found mapProject
		switch {
		case req.Kind == action.SessionResume:
			projectTarget := req.Target
			if agyResume && origin.cwd != "" {
				projectTarget = ""
			}
			want, found, err = s.resumeProject(r.Context(), body.Params, origin.cwd, projectTarget, dir)
			req.ResumeAt = found.resumeDirectory()
			if err == nil && want == nil && dir == "" && origin.project > 0 {
				want, found, req.ResumeAt, err = s.recordedProject(r.Context(), origin.project, origin.cwd)
			}
			if agyResume && dir != "" && origin.project > 0 && err != nil && origin.cwd != "" {
				// If the original worktree was removed, allow forking into another
				// directory of the same recorded project.
				if namedWant, named, nerr := s.projectIn(r.Context(), dir); nerr == nil && named.project.ID == origin.project {
					want, found, req.ResumeAt, err = namedWant, named, nil, nil
				}
			}
			if err == nil && agyResume && dir != "" && want != nil && origin.cwd != "" && cleanDir(dir) != cleanDir(origin.cwd) {
				if clean, cerr := store.CheckProjectPath(dir, s.db.ProjectRoots()); cerr != nil {
					err = cerr
				} else {
					want.Path = clean
					req.ResumeAt = nil
					req.Fork = true
				}
			}
			if err == nil && want != nil {
				if agyResume {
					err = s.asAgy(r.Context(), want, found)
				} else {
					err = s.asClaude(r.Context(), want, found)
				}
			}
		case dir != "":
			want, found, err = s.projectIn(r.Context(), dir)
		default:
			want, found, err = s.launchProject(r.Context(), body.Params, origin.cwd, req.Target)
		}
		if err == nil {
			err = s.serves(s.startOf(agent, want))
		}
		if err == nil && agyResume {
			want, err = s.agyResumeBinding(r.Context(), &req, body.Params, origin, waking, want, found)
		}
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errResumeUnavailable) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		if req.Kind == action.SessionResume && name == "" {
			name = origin.ranAs
		}
		if want != nil {
			// The name a new session is asked under is its name, the
			// project's own when none is asked; a name taken gets a free
			// one after it from the executor.
			if req.Kind == action.SessionOpen {
				if req.Target == "" {
					req.Target = want.Session
				}
				want.Session, body.Target = req.Target, req.Target
			}
			if req.Kind == action.SessionResume {
				if name == "" && agyResume {
					name = want.Session
				}
				if name != "" {
					want.Session, req.Target, body.Target = name, name, name
				}
			}
			req.Project, contour, opened = want, found.profile.Name, found
			params = map[string]any{"project": found.project.ID, "path": want.Path}
			if agyResume {
				params["agent"], params["contour"], params["session"] = req.Agent, req.Contour, req.Resume
				if want.Account != nil {
					params["account"] = want.Account.Name
				}
				if req.Fork {
					params["fork"] = true
				}
			}
			if givenRole != nil {
				want.Role, params["role"] = &action.OpenRole{Text: *givenRole, Opener: opener}, *givenRole
			}
			if parent != "" {
				want.Parent, params["parent"] = parent, parent
			}
			if req.Kind == action.SessionOpen && agent != "" {
				launch, err := withAgent(want.Launch, agent)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				want.Launch = launch
				params["agent"] = agent
				if err := s.startOn(r.Context(), want, found, agent); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
			if req.Kind == action.SessionOpen {
				err = s.pickAccount(want, found, body.Params, params)
			} else if !agyResume && body.Params["account"] != nil {
				err = errors.New("an account is picked for a new session alone: a conversation resumed goes on on " +
					"the account the map binds")
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if waking == nil {
				if err := homeless(want, found); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
			if err := s.helperStart(want, body.Params, params); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if want.OpenedBy != "" {
				params["openedBy"] = want.OpenedBy
			}
			if want.Codex != nil {
				params["codex"] = want.Codex
			}
		} else if req.Kind == action.SessionOpen && s.startOf(agent, nil) == schema.AgentCodex {
			http.Error(w, "codex starts only in a project of the map: its daemon is the one of the project's contour, "+
				"and a session the map does not hold has no contour to take it from", http.StatusBadRequest)
			return
		} else if req.Kind == action.SessionOpen && s.startOf(agent, nil) == schema.AgentAgy {
			http.Error(w, "Gemini starts only in a project of the map: its home is the one of the project's contour, "+
				"and a session the map does not hold has no contour to take it from", http.StatusBadRequest)
			return
		} else if givenRole != nil {
			http.Error(w, "a role is given only to a session of a project of the map: the panel knows no account "+
				"to keep it under for a session the map does not hold", http.StatusBadRequest)
			return
		} else if agyResume {
			if name != "" {
				req.Target, body.Target = name, name
			} else if req.Target != "" {
				body.Target = req.Target
			} else if body.Target != "" {
				req.Target = body.Target
			}
			contour = req.Contour
			params = map[string]any{"agent": req.Agent, "contour": req.Contour, "session": req.Resume}
			if parent != "" {
				req.Parent, params["parent"] = parent, parent
			}
			if req.Account != nil {
				params["account"] = req.Account.Name
			}
		} else if body.Params["account"] != nil {
			http.Error(w, "an account is picked only for a session of a project of the map: its accounts are the "+
				"ones of the project's contour", http.StatusBadRequest)
			return
		}
	}

	if action.TermKind(req.Kind) {
		termParams, err := s.termRequest(r.Context(), &req, body.Target, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		params, body.Target = termParams, req.Target
	}

	if req.Kind == action.SessionRestart {
		plan, err := s.restartPlan(r.Context(), body.Target, body.Params)
		if err == nil && plan.Project != nil && plan.Conversation != "" && plan.Resume == "" && plan.Intent == "" && !plan.Clean {
			live, _ := s.host.LiveSessionOf(plan.Conversation)
			plan.Project.Launch, err = s.restartWithHandoff(r.Context(), live, plan.ProjectID, plan.Project.Launch)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Target, body.Target, req.Resume, req.Conversation = plan.Name, plan.Name, plan.Resume, plan.Conversation
		req.Text, req.Clean, req.Agent = plan.Intent, plan.Clean, plan.Agent
		if plan.Project != nil {
			req.Project = plan.Project
			params = map[string]any{"project": plan.ProjectID, "path": plan.Project.Path}
			noteGone(params, plan.AccountGone)
		}
		if plan.Clean {
			if params == nil {
				params = map[string]any{}
			}
			params["clean"] = true
		}
		if plan.Resume != "" {
			if params == nil {
				params = map[string]any{}
			}
			params["resume"] = plan.Resume
		}
		if plan.Intent != "" {
			if params == nil {
				params = map[string]any{}
			}
			params["intent"] = plan.Intent
		}
	}
	if req.Kind == action.SessionReset {
		plan, err := s.restartPlan(r.Context(), body.Target, body.Params)
		if err == nil && plan.Resume != "" {
			err = errors.New("a context reset starts a fresh context and cannot resume a conversation")
		}
		composed := plan.Intent
		if err == nil && !plan.Clean && composed == "" && s.host != nil {
			live, ok := s.host.LiveSession(plan.Name)
			if plan.Conversation != "" {
				live, ok = s.host.LiveSessionOf(plan.Conversation)
			}
			if ok {
				var launch json.RawMessage
				if plan.Project != nil {
					launch = plan.Project.Launch
				}
				composed, err = s.composeResetContext(r.Context(), live, plan.ProjectID, launch, "")
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Target, body.Target, req.Conversation = plan.Name, plan.Name, plan.Conversation
		// A reset without preparation is signed as a reset cycle would sign it.
		req.Text, req.Clean, req.Agent = resetOpening(store.RestartCycle{Finish: store.PrepareReset}, composed), plan.Clean, plan.Agent
		if plan.Project != nil {
			req.Project = plan.Project
			params = map[string]any{"project": plan.ProjectID, "path": plan.Project.Path}
			noteGone(params, plan.AccountGone)
		}
		if plan.Clean {
			if params == nil {
				params = map[string]any{}
			}
			params["clean"] = true
		}
		if composed != "" {
			if params == nil {
				params = map[string]any{}
			}
			params["chars"] = len([]rune(composed))
		}
	}

	if req.Kind == action.SessionMove {
		plan, status, err := s.movePlan(r.Context(), body.Target, body.Params, moveCaller, moveChildConv)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		req.Target, body.Target = plan.Name, plan.Name
		req.Conversation, req.Caller = plan.Conversation, plan.Caller
		req.Project, req.Text, req.Anyway = plan.Project, plan.Intent, plan.Anyway
		params = map[string]any{
			"project":      plan.ProjectID,
			"from":         plan.FromDir,
			"path":         plan.Project.Path,
			"conversation": plan.Conversation,
		}
		if plan.Caller != "" {
			params["caller"] = plan.Caller
		}
		if plan.Intent != "" {
			params["chars"] = len([]rune(plan.Intent))
		}
		if plan.Anyway {
			params["anyway"] = true
		}
	}

	if req.Kind == action.SessionBGAttach {
		req.Terminal = newTermID()
	}
	if req.Kind == action.SessionBGAdopt {
		if s.host == nil {
			http.Error(w, "the host snapshot is unavailable", http.StatusServiceUnavailable)
			return
		}
		live, ok := s.host.LiveSession(body.Target)
		if !ok || live.Transport != "bg" {
			http.Error(w, "the background session is no longer live", http.StatusConflict)
			return
		}
		want, found, err := s.launchProject(r.Context(), nil, live.CWD, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if want == nil {
			http.Error(w, "the background session needs a project from the map before moving to the panel", http.StatusBadRequest)
			return
		}
		// The session goes on on the home it runs on, which the executor
		// reads off it.
		want.Session, want.Account = live.Name, nil
		req.Project = want
		params = map[string]any{"project": found.project.ID, "path": want.Path}
	}
	if req.Kind == action.SessionSwitch {
		to, _ := body.Params["to"].(string)
		force, _ := body.Params["force"].(bool)
		window, _ := body.Params["window"].(bool)
		plan, err := s.switchPlan(r.Context(), body.Target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if to != plan.To {
			http.Error(w, fmt.Sprintf("session %s cannot move to %q: %s", body.Target, to, plan.why()), http.StatusBadRequest)
			return
		}
		req.Switch, req.Project = &action.Switch{To: to, Force: force, Window: window}, plan.Project
		params = map[string]any{"to": to, "project": plan.ProjectID, "path": plan.Project.Path}
		noteGone(params, plan.AccountGone)
		if force {
			params["force"] = true
		}
		if window {
			params["window"] = true
		}
	}

	answeredConversation := ""
	if req.Kind == action.SessionAnswer && s.host != nil {
		if child, ok := s.host.LiveSession(req.Target); ok {
			answeredConversation = child.SessionID
		}
	}
	form := req
	form.ID = "form"
	if err := form.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	deviceName := s.deviceName(r)
	if saved, ok := r.Context().Value(sleepResumeKey{}).(store.LivingSession); ok && req.Kind == action.SessionResume && req.Project != nil {
		if saved.Agent == schema.AgentAgy {
			if saved.Transport != "" {
				launch := map[string]any{}
				if len(req.Project.Launch) > 0 {
					if err := json.Unmarshal(req.Project.Launch, &launch); err != nil {
						historyError(w, err)
						return
					}
				}
				launch["agyTransport"], launch["agent"] = saved.Transport, schema.AgentAgy
				raw, err := json.Marshal(launch)
				if err != nil {
					historyError(w, err)
					return
				}
				req.Project.Launch = raw
			}
		} else {
			launch := map[string]any{}
			if err := json.Unmarshal(req.Project.Launch, &launch); err != nil {
				historyError(w, err)
				return
			}
			transport := saved.Transport
			if transport == "" {
				transport = schema.TransportTmux
			}
			launch["transport"], launch["agent"] = transport, schema.AgentClaude
			raw, err := json.Marshal(launch)
			if err != nil {
				historyError(w, err)
				return
			}
			req.Project.Launch = raw
		}
		if saved.CWD != "" {
			req.Project.Path = saved.CWD
		}
		wokenOn(req.Project, saved.ConfigDir, opened.profile)
		req.Project.OpenedBy = saved.OpenedBy
		if saved.OpenedBy != "" {
			params["openedBy"] = saved.OpenedBy
		}
	}
	// An automatic resume of claude or Gemini leaves out the map's opening
	// message; a thread of codex goes on in its daemon with no message of the
	// panel's.
	if automatic, _ := r.Context().Value(automaticActionKey{}).(string); automatic != "" && req.Kind == action.SessionResume && req.Agent != action.ResumeCodex {
		req.Silent = true
		if params == nil {
			params = map[string]any{}
		}
		params["silent"], params["session"] = true, req.Resume
		// A wake or a revive brings back the session the name held, with
		// the start it was given. A wake goes on the home it ran on, which
		// wokenOn named: only the launch of the start is laid over it.
		if _, waking := r.Context().Value(sleepResumeKey{}).(store.LivingSession); waking && req.Project != nil {
			start, err := s.keptStart(r.Context(), req.Target)
			if err == nil && start.Agent == action.LaunchAgent(req.Project.Launch) {
				req.Project.Launch, err = withStart(req.Project.Launch, start)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		} else if req.Project != nil {
			gone, err := s.startOver(r.Context(), req.Target, req.Project, opened)
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			noteGone(params, gone)
			if req.Agent == action.ResumeAgy {
				if req.Project.Account != nil {
					params["account"] = req.Project.Account.Name
				} else {
					delete(params, "account")
				}
			}
		}
	}

	var journalID int64
	var logged bool
	if s.db != nil {
		id, err := s.logActionAttempt(r, body.Kind, body.Target, params)
		if err != nil {
			log.Printf("action log: %v", err)
			if automatic, _ := r.Context().Value(automaticActionKey{}).(string); automatic != "" {
				http.Error(w, "the automatic action could not be journaled", http.StatusServiceUnavailable)
				return
			}
		} else {
			journalID, logged = id, true
		}
	}

	req.ID = requestID(journalID)
	req.Device = deviceName

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), action.Timeout(req.Kind, execTimeout))
	defer cancel()

	var closedName, closedConv string
	if (req.Kind == action.SessionClose || req.Kind == action.SessionKill) && !req.Sleeping {
		closedName, closedConv = s.closedSessionTarget(req)
	}

	resp, err := s.doAction(ctx, req)
	if resp.OK && parentNote != "" {
		resp.Detail += "; " + parentNote
	}
	outcome := store.ActionOutcome{
		Result:   store.ActionOK,
		Detail:   resp.Detail,
		Duration: time.Duration(resp.DurationMs) * time.Millisecond,
	}
	switch {
	case errors.Is(err, action.ErrUnavailable):
		outcome.Result, outcome.Error = store.ActionRejected, "executor is unavailable"
	case err != nil:
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
	case !resp.OK:
		outcome.Result, outcome.Error = store.ActionFailed, resp.Error
	}
	if outcome.Result == store.ActionOK && answeredConversation != "" && s.db != nil {
		if err := s.db.AnswerParentQuestion(ctx, answeredConversation, "ask:"+req.Answer.AskID, req.Caller); err != nil {
			log.Printf("the answered child question was not marked for pushes: %v", err)
		}
	}

	if outcome.Result == store.ActionOK && s.watch != nil {
		s.watch.Expect(req.Kind, req.Target)
	}
	if outcome.Result == store.ActionOK {
		automatic, _ := r.Context().Value(automaticActionKey{}).(string)
		if err := s.keepStart(ctx, req, resp, params, automatic != ""); err != nil {
			log.Printf("the start of session %s was not kept: %v", req.Target, err)
		}
	}

	secretUndelivered := req.Kind == action.SecretPut && actAnswer != nil && !secretLive && resp.SecretPath != "" && outcome.Result != store.ActionOK
	if secretUndelivered {
		outcome.Result = store.ActionOK
		outcome.Error = ""
		outcome.Detail = "the secret was saved; no live session to deliver to"
		resp.Detail = outcome.Detail
	}

	var needsErr error
	if req.Kind == action.PluginAction && outcome.Result == store.ActionOK && resp.PluginAction != nil && !resp.PluginAction.IsError {
		if verr := plugin.ValidateActionResult(resp.PluginAction.StructuredContent); verr != nil {
			needsErr = verr
			outcome.Result = store.ActionFailed
			outcome.Error = verr.Error()
		}
	}

	if logged {
		if err := s.db.LogResult(ctx, journalID, outcome); err != nil {
			log.Printf("action log, outcome: %v", err)
		}
	}

	log.Printf("%s: %s %s — %s%s", auth.ClientIP(r), body.Kind, body.Target, outcome.Result,
		note(outcome.Error))

	if req.Kind == action.SecretPut && s.db != nil && secretActs && (outcome.Result == store.ActionOK || resp.SecretPath != "") {
		path := resp.SecretPath
		if path == "" {
			files, err := s.exec.Secrets(ctx)
			if err == nil && files != nil && files.Dir != "" {
				path = filepath.Join(files.Dir, req.Secret.Name)
			}
		}
		if path == "" {
			http.Error(w, "the secret was saved but its path was not read; do not resend it blindly", http.StatusServiceUnavailable)
			return
		}
		var saved error
		if actAnswer != nil {
			if secretUndelivered {
				saved = actAnswer.lease.SaveSecretUndelivered(ctx, path)
			} else {
				saved = actAnswer.lease.SaveSecret(ctx, path)
			}
		}
		// The file serves every session that asked for this name, not only the one the pad was opened from.
		if saved == nil {
			saved = s.db.AnswerSecrets(ctx, req.Secret.Name, path)
		}
		if saved != nil {
			http.Error(w, "the secret was saved but its mark was not saved; do not resend it blindly", http.StatusServiceUnavailable)
			return
		}
	}
	if outcome.Result != store.ActionOK {
		if req.Kind == action.PluginAction {
			if needsErr != nil {
				st := s.recordPluginErrorStatus(req.Target, needsErr)
				writeMappedPluginErr(w, needsErr, &st)
				return
			}
			var st PluginInstanceStatus
			if err != nil {
				st = s.recordPluginErrorStatus(req.Target, err)
			} else {
				st = s.recordPluginErrorStatus(req.Target, &action.PluginError{
					Code:           resp.Code,
					Message:        resp.Error,
					MissingSecrets: resp.MissingSecrets,
				})
				if st.Code == "" {
					st.Code = pluginErrToolError
				}
			}
			status := http.StatusBadGateway
			if outcome.Result == store.ActionRejected {
				status = http.StatusServiceUnavailable
			} else if st.Code != "" {
				status = statusCodeForPluginErr(st.Code)
			}
			writePluginError(w, status, st.Code, outcome.Error, nil, st.MissingSecrets, &st)
			return
		}
		status := http.StatusBadGateway
		if outcome.Result == store.ActionRejected {
			status = http.StatusServiceUnavailable
		}
		out := map[string]any{"error": outcome.Error, "logged": logged}
		if err == nil && resp.Code != "" {
			out["code"] = resp.Code
			switch resp.Code {
			case action.SessionNotFound:
				status = http.StatusNotFound
			case action.SessionAmbiguous:
				status = http.StatusConflict
			}
		}
		writeStatusJSON(w, status, out)
		return
	}
	if actAnswer != nil && req.Kind != action.SecretPut {
		if err := actAnswer.lease.Finish(ctx, actAnswer.answer, actAnswer.note); err != nil {
			http.Error(w, "the answer was delivered but its mark was not saved; do not resend it blindly", http.StatusServiceUnavailable)
			return
		}
	}
	if (req.Kind == action.SessionClose || req.Kind == action.SessionKill) && !req.Sleeping {
		// A close coming from pausedAction holds pauseMu and declines claims
		// itself once that lock is released, so waking a sleeping sender cannot deadlock.
		if internal, _ := r.Context().Value(sleepActionKey{}).(bool); !internal {
			s.declineClosedSessionClaims(ctx, closedName, closedConv)
		}
	}

	out := map[string]any{"ok": true, "detail": resp.Detail, "logged": logged}
	if secretUndelivered {
		out["undelivered"] = true
	}
	if req.Kind == action.TermStart {
		out["id"] = req.Target
	}
	if req.Kind == action.SessionBGAttach {
		out["id"] = req.Terminal
	}
	if contour != "" {
		out["contour"] = contour
	}
	if resp.Session != "" {
		out["session"] = resp.Session
	}
	if req.Kind == action.PluginAction {
		now := formatTimeRFC3339(time.Now())
		st := PluginInstanceStatus{State: pluginStateOK, MissingSecrets: []string{}, CheckedAt: now}
		s.pluginRT().setStatus(req.Target, st)
		res := PluginActionResult{Content: []plugin.ToolContentBlock{}}
		if resp.PluginAction != nil {
			if len(resp.PluginAction.Content) > 0 {
				_ = json.Unmarshal(resp.PluginAction.Content, &res.Content)
				if res.Content == nil {
					res.Content = []plugin.ToolContentBlock{}
				}
			}
			res.StructuredContent = resp.PluginAction.StructuredContent
			res.IsError = resp.PluginAction.IsError
		}
		out["result"] = res
		out["status"] = st
	}
	writeJSON(w, out)
}

func (s *Server) logActionAttempt(r *http.Request, kind, target string, params map[string]any) (int64, error) {
	if s.db == nil {
		return 0, errors.New("the database is not configured")
	}
	var deviceID int64
	if s.auth != nil {
		deviceID = s.auth.CurrentDevice(r)
	}
	return s.db.LogAttempt(r.Context(), store.Action{DeviceID: deviceRef(deviceID), DeviceName: s.deviceName(r),
		Kind: kind, Target: target, Params: params})
}

// These requests describe work already accepted by the private observers'
// socket. They share the action journal, but cannot cross the action socket:
// that would give the service a way to run the recorded command on the host.
func (s *Server) recordWork(w http.ResponseWriter, r *http.Request, kind action.Kind, target string, params map[string]any) {
	if local, _ := r.Context().Value(localKey{}).(bool); !local {
		http.Error(w, "work records are accepted only on the local listener", http.StatusForbidden)
		return
	}
	record, detail, err := workRecordFromParams(kind, target, params)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := s.logActionAttempt(r, string(kind), target, record.Params())
	if err == nil {
		err = s.db.LogResult(r.Context(), id, store.ActionOutcome{Result: store.ActionOK, Detail: detail})
	}
	if err != nil {
		log.Printf("work record: %v", err)
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the journal record was not completed: " + err.Error(), "logged": false})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "detail": detail, "logged": true})
}

func (s *Server) apiSessionPermission(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose session to look at", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	perm, err := s.exec.Permission(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if perm == nil {
		writeJSON(w, map[string]any{"state": "none"})
		return
	}
	writeJSON(w, map[string]any{"state": "ok", "permission": perm})
}

func (s *Server) apiSessionWindow(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose session window to look at", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	win, err := s.exec.Window(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if win == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor did not answer the question about the window"})
		return
	}
	if win.Open {
		writeJSON(w, map[string]any{"state": "open"})
		return
	}
	writeJSON(w, map[string]any{"state": "none"})
}

// apiSessionModels says what a live session can be switched to: the models
// its claude lists and the mode and effort it runs with, beside the catalogue
// of the account — the models a terminal takes by id, and the older ones a
// list of aliases leaves out. A codex session lists the catalogue of its own
// daemon, and its answer carries no catalogue of claude's: those are models
// a codex session cannot be switched to.
func (s *Server) apiSessionModels(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose models to list", http.StatusBadRequest)
		return
	}
	out := map[string]any{"catalog": s.modelCatalog()}
	if s.exec == nil {
		out["state"], out["reason"] = "unknown", "the executor is not configured"
		writeJSON(w, out)
		return
	}
	models, err := s.exec.Models(r.Context(), name)
	if err != nil {
		out["state"], out["reason"] = "unknown", err.Error()
		writeJSON(w, out)
		return
	}
	if models == nil {
		out["state"], out["reason"] = "unknown", "the executor did not answer the question about the models"
		writeJSON(w, out)
		return
	}
	out["state"], out["session"] = "ok", models
	if models.Agent == schema.AgentCodex || models.Agent == schema.AgentAgy {
		delete(out, "catalog")
	}
	writeJSON(w, out)
}

// apiAgyModels says what Gemini offers to pick from: the filtered Gemini and
// Orchestrator models the host's agy lists, with the efforts each takes.
func (s *Server) apiAgyModels(w http.ResponseWriter, r *http.Request) {
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	models, err := s.exec.AgyModels(r.Context())
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if models == nil {
		models = []action.CodexModel{}
	}
	for i := range models {
		if models[i].Efforts == nil {
			models[i].Efforts = []string{}
		}
	}
	writeJSON(w, map[string]any{"state": "ok", "models": models})
}

// apiCodexModels says what codex offers to pick from: the models the daemon
// of a codex home lists, with the efforts each takes. It names no session —
// a launch parameter is picked before any session runs — and may name the
// contour whose daemon to ask (?contour=): a daemon lists the catalogue of its
// own release, and contours update theirs apart. Without it the first daemon
// that answers is asked. A working contour with no codex home of its own is
// asked through the account of codex it is bound to, which the map knows and
// the host does not.
func (s *Server) apiCodexModels(w http.ResponseWriter, r *http.Request) {
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	contour := r.URL.Query().Get("contour")
	models, err := s.exec.CodexModels(r.Context(), contour, s.boundCodex(r.Context(), contour))
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	// The list crosses the socket with omitempty and arrives as nothing when
	// it is empty; the screen is handed a list either way, and so is every
	// model's list of efforts.
	if models == nil {
		models = []action.CodexModel{}
	}
	for i := range models {
		if models[i].Efforts == nil {
			models[i].Efforts = []string{}
		}
	}
	writeJSON(w, map[string]any{"state": "ok", "models": models})
}

// boundCodex is the account of codex a contour of the map is bound to, by
// name; empty with none, or with no map to ask.
func (s *Server) boundCodex(ctx context.Context, contour string) string {
	if contour == "" || s.db == nil {
		return ""
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return ""
	}
	for _, p := range list {
		if p.Name != contour {
			continue
		}
		for _, a := range p.Accounts {
			if a.ID == p.Bindings[schema.AgentCodex] && a.Agent == schema.AgentCodex {
				return a.Name
			}
		}
	}
	return ""
}

// apiSessionProcesses says which background terminals the turns of a codex
// session left running.
func (s *Server) apiSessionProcesses(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose background terminals to list", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	list, err := s.exec.Processes(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	// The list crosses the socket with omitempty and arrives as nothing when it
	// is empty; the screen is handed a list either way.
	if list == nil {
		list = []action.Process{}
	}
	writeJSON(w, map[string]any{"state": "ok", "processes": list})
}

// apiSessionMcp says what a live session knows about its MCP servers;
// discover=1 asks a codex session for them as configured now, which starts
// every server of its thread anew.
func (s *Server) apiSessionMcp(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose MCP servers to list", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	mcp, err := s.exec.Mcp(r.Context(), name, r.URL.Query().Get("discover") == "1")
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if mcp == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor did not answer the question about MCP"})
		return
	}
	// The list crosses the socket with omitempty and arrives as nothing when it
	// is empty; the screen is handed a list either way.
	servers := mcp.Servers
	if servers == nil {
		servers = []action.McpServer{}
	}
	out := map[string]any{"state": "ok", "transport": mcp.Transport, "servers": servers}
	// A codex session says so: its servers are codex's, and it has no
	// reconnect or switch of claude's.
	if mcp.Agent != "" {
		out["agent"] = mcp.Agent
	}
	writeJSON(w, out)
}

// apiSessionStatus says what a live session says about itself.
func (s *Server) apiSessionStatus(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said which session to ask", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	status, err := s.exec.Status(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if status == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor did not answer the question about the session"})
		return
	}
	writeJSON(w, map[string]any{"state": "ok", "transport": status.Transport, "version": status.Version,
		"account": status.Account})
}

// apiSessionSetup says what a live session is set up with, one read-only
// screen at a time. The part asked for goes out as a list or an object even
// when it is empty: the socket drops an empty one, and the screen reads it
// without guarding against its absence.
func (s *Server) apiSessionSetup(w http.ResponseWriter, r *http.Request) {
	name, part := r.URL.Query().Get("name"), r.URL.Query().Get("part")
	if name == "" {
		http.Error(w, "it is not said which session to ask", http.StatusBadRequest)
		return
	}
	if !action.SetupParts[part] {
		http.Error(w, fmt.Sprintf("there is no screen %q of what a session is set up with", part), http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	setup, err := s.exec.Setup(r.Context(), name, part)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if setup == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor did not answer the question about the settings"})
		return
	}
	out := map[string]any{"state": "ok", "transport": setup.Transport}
	if setup.Agent != "" {
		out["agent"] = setup.Agent
	}
	if setup.Transport == action.SwitchStream {
		out[part] = setupPart(setup, part)
	}
	writeJSON(w, out)
}

func setupPart(setup *action.Setup, part string) any {
	switch part {
	case action.SetupHooks:
		if setup.Hooks != nil {
			return setup.Hooks
		}
		return &action.Hooks{Events: []action.HookEvent{}, Hooks: []action.Hook{}}
	case action.SetupMemory:
		if setup.Memory != nil {
			return setup.Memory
		}
		return &action.Memory{Files: []action.MemoryFile{}, Folders: []action.MemoryFile{}, Memories: []action.SavedMemory{}}
	case action.SetupSkills:
		if setup.Skills != nil {
			return setup.Skills
		}
		return []action.Skill{}
	case action.SetupAgents:
		if setup.Agents != nil {
			return setup.Agents
		}
		return []action.AgentType{}
	}
	if setup.Config != nil {
		return setup.Config
	}
	return []action.ConfigEntry{}
}

// apiSessionCommands says which commands a live session takes, with what each
// does. A terminal lists none, and the composer keeps to the panel's own.
func (s *Server) apiSessionCommands(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said whose commands to list", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	commands, err := s.exec.Commands(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": err.Error()})
		return
	}
	if commands == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor did not answer the question about commands"})
		return
	}
	list := commands.List
	if list == nil {
		list = []action.SlashCommand{}
	}
	writeJSON(w, map[string]any{"state": "ok", "transport": commands.Transport, "list": list})
}

// sideBodyMax bounds a question aside with its side chat: the executor holds
// them to their own limits, and this one keeps a body from being read whole
// before that.
const sideBodyMax = 4 << 20

// apiSessionSide asks a live session a question aside. The answer goes back to
// the one who asked and nowhere else: it is not in the conversation, and the
// panel does not keep it either.
func (s *Server) apiSessionSide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string            `json:"name"`
		Question string            `json:"question"`
		History  []action.SideTurn `json:"history"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideBodyMax)).Decode(&body); err != nil {
		http.Error(w, "the question was not read: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.Name == "" || strings.TrimSpace(body.Question) == "" {
		http.Error(w, "a question aside needs the session and the question", http.StatusBadRequest)
		return
	}
	if s.exec == nil {
		writeJSON(w, map[string]any{"state": "unknown", "reason": "the executor is not configured"})
		return
	}
	side, err := s.exec.Side(r.Context(), body.Name, body.Question, body.History)
	if err != nil {
		writeJSON(w, map[string]any{"state": "failed", "reason": err.Error()})
		return
	}
	if side == nil {
		writeJSON(w, map[string]any{"state": "failed", "reason": "the executor did not answer the question aside"})
		return
	}
	writeJSON(w, map[string]any{"state": "ok", "answer": side.Answer})
}

// apiSessionSwitch says which way a live session can move between the console
// and the feed, so the conversation header offers only the way that works.
func (s *Server) apiSessionSwitch(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "it is not said which session to move", http.StatusBadRequest)
		return
	}
	plan, err := s.switchPlan(r.Context(), name)
	if err != nil {
		writeJSON(w, map[string]any{"to": "", "reason": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"to": plan.To})
}

// switchWay is where a live session can move, and what it is started with
// there. AccountGone says why the account of the session's start was not laid
// over the binding, for the journal.
type switchWay struct {
	To          string
	Project     *action.Project
	ProjectID   int
	AccountGone string
}

func (p switchWay) why() string {
	if p.To == action.SwitchConsole {
		return "it is on the stream already"
	}
	return "it is in tmux already"
}

// switchPlan finds where a live session can move. A session on the stream can
// always go to tmux. A session in tmux goes to the stream only when its project
// is set to live there: which projects live on the stream is decided in the
// map, not by a button in one conversation.
func (s *Server) switchPlan(ctx context.Context, name string) (switchWay, error) {
	if s.host == nil {
		return switchWay{}, errors.New("the host snapshot is not configured")
	}
	live, ok := s.host.LiveSession(name)
	if !ok {
		return switchWay{}, fmt.Errorf("there is no live session %q", name)
	}
	if live.SessionID == "" || live.CWD == "" {
		return switchWay{}, fmt.Errorf("session %q has no conversation to carry over yet", name)
	}
	if live.Outside {
		return switchWay{}, fmt.Errorf("session %q was started outside the panel: it lives on no stream and in "+
			"no tmux the panel reaches, so there is no side to move it from", name)
	}
	if live.Agent == schema.AgentAgy {
		want, found, err := s.launchProject(ctx, nil, live.CWD, "")
		if err != nil {
			return switchWay{}, err
		}
		if want == nil {
			return switchWay{}, fmt.Errorf("session %q runs in %s, which is not a project from the map: "+
				"the panel does not know how to start it again", name, live.CWD)
		}
		if err := s.asAgy(ctx, want, found); err != nil {
			return switchWay{}, err
		}
		want.Session, want.Parent = name, live.OpenedBy()
		gone, err := s.startOver(ctx, name, want, found)
		if err != nil {
			return switchWay{}, err
		}
		if live.AgyHome != "" {
			// Switching keeps the conversation in the account home holding its SQLite database.
			if c, a, n, parsed := contourhome.Parse(live.AgyHome); parsed && a == schema.AgentAgy && c == found.profile.Name {
				if acc, exists := findAgyAccount([]store.Profile{found.profile}, c, n); exists {
					want.Account, want.ConfigDir, want.Contour = startRef(c, acc), "", ""
				}
			}
		}
		to := action.SwitchStream
		if live.Transport == action.SwitchStream {
			to = action.SwitchConsole
		}
		return switchWay{To: to, Project: want, ProjectID: found.project.ID, AccountGone: gone}, nil
	}
	want, found, err := s.launchProject(ctx, nil, live.CWD, "")
	if err != nil {
		return switchWay{}, err
	}
	if want == nil {
		return switchWay{}, fmt.Errorf("session %q runs in %s, which is not a project from the map: "+
			"the panel does not know how to start it again", name, live.CWD)
	}
	if err := s.asClaude(ctx, want, found); err != nil {
		return switchWay{}, err
	}
	want.Session, want.Parent = name, live.OpenedBy()
	// A move keeps the name, and the start the session was given comes along;
	// the executor lays over it what was picked in the session since.
	var gone string
	if live.Agent != schema.AgentCodex {
		if gone, err = s.startOver(ctx, name, want, found); err != nil {
			return switchWay{}, err
		}
	}
	if err := homeless(want, found); err != nil {
		return switchWay{}, err
	}
	if live.Transport == action.SwitchStream {
		return switchWay{To: action.SwitchConsole, Project: want, ProjectID: found.project.ID, AccountGone: gone}, nil
	}
	var launch struct {
		Transport string `json:"transport"`
	}
	_ = json.Unmarshal(want.Launch, &launch)
	if launch.Transport != action.SwitchStream {
		return switchWay{}, fmt.Errorf("the project of session %q lives in tmux", name)
	}
	return switchWay{To: action.SwitchStream, Project: want, ProjectID: found.project.ID, AccountGone: gone}, nil
}

// restartWay is the session a restart is about, what it comes back as, the
// conversation it goes on with when it does not start anew, and the one it is
// asked for by.
// closeTarget finds the session a close is about. A session closing itself
// names its conversation — a thread of codex its thread — since it does not
// know the name the panel calls it by, and the close goes to the session the
// snapshot finds running it, with the conversation: the executor closes that
// session only while it still runs it. A close the screen asks for names the
// session alone.
func (s *Server) closeTarget(name string, params map[string]any) (string, string, error) {
	conversation, _ := params["conversation"].(string)
	if conversation == "" {
		return name, "", nil
	}
	if s.host == nil {
		if name == "" {
			return "", "", fmt.Errorf("the live sessions are not known, so the session of conversation %s is not "+
				"found", conversation)
		}
		return name, conversation, nil
	}
	live, ok := s.host.LiveSessionOf(conversation)
	if !ok {
		return "", "", fmt.Errorf("no live session runs conversation %s", conversation)
	}
	if name != "" && name != live.Name {
		return "", "", fmt.Errorf("conversation %s runs in session %s, not in %s", conversation, live.Name, name)
	}
	return live.Name, conversation, nil
}

type restartWay struct {
	Name         string
	Project      *action.Project
	ProjectID    int
	Resume       string
	Conversation string
	// Intent goes first in the conversation, in place of the map's restart message.
	Intent string
	Clean  bool
	Agent  string
	// AccountGone says why the account of the session's start was not laid
	// over the binding, for the journal.
	AccountGone string
}

// restartPlan finds the session a restart is about and the project it comes
// back with. A session restarting itself names its conversation, since it does
// not know the name the panel calls it by. The project is the map's, found by
// where the session works, and its first message is the one the map says to
// send after a restart; a session no project of the map holds goes without
// one, and the executor restarts it only if it is the host's main session.
// With resume the new session goes on with the conversation the old one ran,
// and with the message it wrote itself to go on with where it wrote one; the
// check refuses that message on a fresh Claude restart. Codex can supply
// its handoff as the first message of a fresh thread too.
// The conversation a session names goes to the executor either way, which
// restarts the session only while it still runs it.
func (s *Server) restartPlan(ctx context.Context, name string, params map[string]any) (restartWay, error) {
	var options struct {
		Conversation string `json:"conversation"`
		Resume       bool   `json:"resume"`
		Clean        bool   `json:"clean"`
		Intent       string `json:"intent"`
	}
	raw, err := json.Marshal(params)
	if err == nil {
		err = json.Unmarshal(raw, &options)
	}
	if err != nil {
		return restartWay{}, fmt.Errorf("invalid restart options: %w", err)
	}
	if options.Clean && (options.Resume || options.Intent != "") {
		return restartWay{}, fmt.Errorf("a clean restart starts a new conversation without a message")
	}
	conversation, resume, intent := options.Conversation, options.Resume, options.Intent
	way := restartWay{Name: name, Conversation: conversation, Intent: intent, Clean: options.Clean}
	if s.host == nil {
		if resume {
			if conversation == "" {
				return restartWay{}, fmt.Errorf("the conversation of session %s is not known, so it cannot go on", name)
			}
			way.Resume = conversation
		}
		return way, nil
	}
	live, ok := s.host.LiveSession(name)
	if conversation != "" {
		if live, ok = s.host.LiveSessionOf(conversation); !ok {
			return restartWay{}, fmt.Errorf("no live session runs conversation %s", conversation)
		}
		if name != "" && name != live.Name {
			return restartWay{}, fmt.Errorf("conversation %s runs in session %s, not in %s", conversation, live.Name, name)
		}
		way.Name = live.Name
	}
	if ok && live.Agent == schema.AgentCodex {
		way.Agent = schema.AgentCodex
	} else if ok && live.Agent == schema.AgentAgy {
		if err := s.serves(schema.AgentAgy); err != nil {
			return restartWay{}, fmt.Errorf("session %s is not restarted: %w", way.Name, err)
		}
		way.Agent = action.ResumeAgy
	}
	if resume {
		if !ok || live.SessionID == "" {
			return restartWay{}, fmt.Errorf("the conversation of session %s is not known, so it cannot go on", name)
		}
		way.Resume = live.SessionID
	}
	if !ok || live.CWD == "" {
		return way, nil
	}
	want, found, err := s.launchProject(ctx, nil, live.CWD, "")
	if err != nil || want == nil {
		return way, err
	}
	switch way.Agent {
	case schema.AgentCodex:
		if action.LaunchAgent(want.Launch) != schema.AgentCodex {
			if want.Launch, err = withAgent(want.Launch, schema.AgentCodex); err != nil {
				return restartWay{}, fmt.Errorf("session %s is not restarted: %w", way.Name, err)
			}
		}
		// A codex thread is replaced in the daemon that holds it, whatever
		// the account its project is bound to now: no home is picked unless
		// the session's saved start names one.
		want.Account, want.ConfigDir = nil, found.profile.ConfigDir
	case action.ResumeAgy:
		if err := s.asAgy(ctx, want, found); err != nil {
			return restartWay{}, fmt.Errorf("session %s is not restarted: %w", way.Name, err)
		}
	default:
		if err := restartsClaude(found.project.Name, want.Launch); err != nil {
			return restartWay{}, fmt.Errorf("session %s is not restarted: %w", way.Name, err)
		}
	}
	want.Session, want.Parent = way.Name, live.OpenedBy()
	launch, err := restartLaunch(want.Launch)
	if err != nil {
		return restartWay{}, fmt.Errorf("session %s cannot be restarted from the map: %w", way.Name, err)
	}
	if way.Clean {
		var values map[string]any
		if err := json.Unmarshal(launch, &values); err != nil {
			return restartWay{}, err
		}
		values["intent"] = ""
		launch, err = json.Marshal(values)
		if err != nil {
			return restartWay{}, err
		}
	}
	want.Launch = launch
	if way.AccountGone, err = s.startOver(ctx, way.Name, want, found); err != nil {
		return restartWay{}, fmt.Errorf("session %s cannot be restarted with its start: %w", way.Name, err)
	}
	if way.Agent == action.ResumeAgy && resume && live.AgyHome != "" {
		// Continuing an agy conversation must stay in the account home that
		// holds its SQLite database, as agy accounts do not share transcripts.
		if c, a, n, parsed := contourhome.Parse(live.AgyHome); parsed && a == schema.AgentAgy && c == found.profile.Name {
			if acc, exists := findAgyAccount([]store.Profile{found.profile}, c, n); exists {
				want.Account, want.ConfigDir, want.Contour = startRef(c, acc), "", ""
			}
		}
	}
	if way.Agent != schema.AgentCodex {
		if err := homeless(want, found); err != nil {
			return restartWay{}, fmt.Errorf("session %s is not restarted: %w", way.Name, err)
		}
	}
	way.Project, way.ProjectID = want, found.project.ID
	return way, nil
}

func (s *Server) restartWithHandoff(ctx context.Context, live host.LiveSession, project int, launch json.RawMessage) (json.RawMessage, error) {
	var values map[string]any
	if err := json.Unmarshal(launch, &values); err != nil {
		return nil, err
	}
	if text, _ := values["intent"].(string); strings.TrimSpace(text) != "" {
		return launch, nil
	}
	own, err := s.exec.Intents(ctx, live.Name)
	if err != nil {
		return nil, fmt.Errorf("the session's restart message cannot be read: %w", err)
	}
	if strings.TrimSpace(own[sessionintent.Restart]) != "" {
		return launch, nil
	}
	// A collector sample says when the session was seen, not when it began;
	// accepting an older handoff would reuse work from before this conversation.
	started, err := time.Parse(time.RFC3339Nano, live.StartedAt)
	if err != nil || started.IsZero() {
		return nil, errors.New(session.RestartHandoffRequired)
	}
	handoff, err := s.db.SessionHandoff(ctx, project, live.SessionID, started)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New(session.RestartHandoffRequired)
	}
	if err != nil {
		return nil, err
	}
	values["intent"] = taskreg.HandoffIntent(handoff.Title, handoff.Key)
	return json.Marshal(values)
}

// restartLaunch returns a project's launch with the message after a restart
// as its first message, in place of the one the project opens with. Where no
// level names one, the session comes back without a message and waits: a
// message nobody wrote would set it to work on its own. The launcher lays
// the session's own restart message over this once its name and account are known.
func restartLaunch(raw json.RawMessage) (json.RawMessage, error) {
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, err
		}
	}
	intent, _ := launch["restartIntent"].(string)
	launch["intent"] = intent
	return json.Marshal(launch)
}

// asClaude puts a session that is claude's whatever its project starts now —
// a conversation a resume goes on, a live session moved between tmux and the
// stream — on claude's home: the account claude is bound to, not codex's.
func (s *Server) asClaude(ctx context.Context, want *action.Project, found mapProject) error {
	if action.LaunchAgent(want.Launch) == schema.AgentClaude {
		return nil
	}
	launch, err := withAgent(want.Launch, schema.AgentClaude)
	if err != nil {
		return err
	}
	want.Launch = launch
	return s.startOn(ctx, want, found, schema.AgentClaude)
}

// asAgy puts a session that is Gemini's whatever its project starts now —
// a live agy session restarted or recovered — on agy's home: the bound agy
// account, or the personal contour alone.
func (s *Server) asAgy(ctx context.Context, want *action.Project, found mapProject) error {
	if action.LaunchAgent(want.Launch) != schema.AgentAgy {
		launch, err := withAgent(want.Launch, schema.AgentAgy)
		if err != nil {
			return err
		}
		want.Launch = launch
	}
	return s.startOn(ctx, want, found, schema.AgentAgy)
}

// asCodex puts a session that is Codex's whatever its project starts now —
// a closed Codex thread recovered after an interrupted restart — on Codex's
// bound account or contour home.
func (s *Server) asCodex(ctx context.Context, want *action.Project, found mapProject) error {
	if action.LaunchAgent(want.Launch) != schema.AgentCodex {
		launch, err := withAgent(want.Launch, schema.AgentCodex)
		if err != nil {
			return err
		}
		want.Launch = launch
	}
	return s.startOn(ctx, want, found, schema.AgentCodex)
}

// withAgent lays the agent a New asked for over the effective launch of its
// project. Only the agent changes: the launch of each agent passes the keys
// of the other over, so the map's choices for both travel as they are.
func withAgent(raw json.RawMessage, agent string) (json.RawMessage, error) {
	return withLaunchField(raw, "agent", agent)
}

func withLaunchField(raw json.RawMessage, key string, value any) (json.RawMessage, error) {
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, fmt.Errorf("the launch of the project was not parsed: %w", err)
		}
	}
	launch[key] = value
	return json.Marshal(launch)
}

func (s *Server) apiExecStatus(w http.ResponseWriter, r *http.Request) {
	if s.exec == nil {
		writeJSON(w, map[string]any{"available": false, "reason": "the executor is not configured"})
		return
	}
	if err := s.exec.Reach(r.Context()); err != nil {
		writeJSON(w, map[string]any{"available": false, "reason": err.Error()})
		return
	}

	kinds, err := s.exec.Kinds(r.Context())
	if err != nil || len(kinds) == 0 {
		writeJSON(w, map[string]any{"available": true})
		return
	}
	if s.db != nil && s.host != nil {
		for _, kind := range kinds {
			if kind == action.SessionSend {
				kinds = append(kinds, action.ProjectPause, action.SessionFinalize, action.SessionPrepareCancel)
				break
			}
		}
		if slices.Contains(kinds, action.SessionSend) && slices.Contains(kinds, action.SessionStop) {
			kinds = append(kinds, action.HostShutdown)
		}
	}
	if s.db != nil && s.host != nil && slices.Contains(kinds, action.SessionLetter) {
		kinds = append(kinds, action.ActWithdraw)
	}
	if slices.Contains(kinds, action.TermStart) && slices.Contains(kinds, action.TermClose) && slices.Contains(kinds, action.TermPeek) {
		kinds = append(kinds, action.ActRun, action.ActStop)
	}
	// Cancelling captures and closes a chain's terminals and tells the session.
	if slices.Contains(kinds, action.TermPeek) && slices.Contains(kinds, action.TermClose) && slices.Contains(kinds, action.SessionSend) {
		kinds = append(kinds, action.ActCancel)
	}
	writeJSON(w, map[string]any{"available": true, "kinds": kinds})
}

// resumeConversation finds the conversation a resume is about using the single
// lookupConversation cascade. Claude resumes may also fall back to the older
// name-only lookup when no conversation identifier is supplied.
func (s *Server) resumeConversation(ctx context.Context, agent, name string, params map[string]any, waking *store.LivingSession) (resumeOrigin, error) {
	id, _ := params["session"].(string)
	id = strings.TrimSpace(id)
	if agent == action.ResumeAgy {
		if id == "" {
			return resumeOrigin{}, errors.New("resuming a session without a conversation id")
		}
		origin, err := s.lookupConversation(ctx, schema.AgentAgy, id, waking)
		if err != nil {
			return resumeOrigin{}, fmt.Errorf("%w: %v", errResumeUnavailable, err)
		}
		return origin, nil
	}
	if s.db == nil {
		return resumeOrigin{}, errors.New("the conversation cannot be resumed: the database is not configured")
	}
	if id != "" {
		origin, err := s.lookupConversation(ctx, agent, id, waking)
		if err != nil {
			return resumeOrigin{}, err
		}
		if origin.cwd == "" && !origin.subagent {
			return resumeOrigin{}, fmt.Errorf("conversation %q is not in the archive of this machine", id)
		}
		return origin, nil
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return resumeOrigin{}, err
	}
	sessionID, cwd, err := s.db.SessionResume(ctx, hostID, name)
	if err != nil {
		return resumeOrigin{}, err
	}
	if sessionID == "" {
		return resumeOrigin{}, fmt.Errorf("there is no conversation of session %q to resume", name)
	}
	if cwd == "" {
		return resumeOrigin{}, fmt.Errorf("the directory of session %q is not known — it cannot be resumed", name)
	}
	return resumeOrigin{sessionID: sessionID, cwd: cwd, ranAs: name}, nil
}

// resumeTarget is the claude resume lookup entry point.
func (s *Server) resumeTarget(r *http.Request, name string, params map[string]any) (sessionID, cwd, ranAs string, project int, err error) {
	origin, err := s.resumeConversation(r.Context(), schema.AgentClaude, name, params, nil)
	if err != nil {
		return "", "", "", 0, err
	}
	return origin.sessionID, origin.cwd, origin.ranAs, origin.project, nil
}
