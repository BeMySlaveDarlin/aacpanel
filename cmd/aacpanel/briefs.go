package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"

	"aacpanel/internal/chat"
	"aacpanel/internal/store"
)

// A brief is named by the session that wrote it, and the name travels in a
// path. Anything outside this shape never reaches the collector.
var briefIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func briefFail(w http.ResponseWriter, err error) {
	if errors.Is(err, chat.ErrUnavailable) {
		http.Error(w, "briefs are unavailable: the session collector on the host does not answer. Is aacpanel-agent running?",
			http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, chat.ErrNoBriefs) {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, err.Error(), http.StatusNotFound)
}

func (s *Server) apiBriefs(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "briefs are unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	session := r.URL.Query().Get("session")
	if session != "" && !uuidRE.MatchString(session) {
		http.Error(w, "the conversation id does not look like an id", http.StatusBadRequest)
		return
	}
	cards, err := s.chat.Briefs(r.Context(), session)
	if err != nil {
		briefFail(w, err)
		return
	}
	if cards == nil {
		cards = []chat.BriefCard{}
	}
	// How far each one has got, in one query rather than one per card. With no
	// database the shelf still lists: the documents are on the host, and only
	// the progress column goes missing.
	births := make(map[string]string, len(cards))
	for _, card := range cards {
		births[card.ID] = card.Born()
	}
	done, sent := map[string]int{}, map[string]bool{}
	if s.db != nil {
		if got, err := s.db.BriefProgress(r.Context(), births); err == nil {
			done = got
		} else {
			log.Printf("the progress of the briefs was not read: %v", err)
		}
		if got, err := s.db.BriefsSent(r.Context(), births); err == nil {
			sent = got
		}
	}
	rows := make([]map[string]any, 0, len(cards))
	for _, card := range cards {
		rows = append(rows, map[string]any{
			"id": card.ID, "sessionId": card.SessionID, "cwd": card.CWD,
			"title": card.Title, "at": card.At,
			"decisions": card.Decisions, "answered": done[card.ID], "sent": sent[card.ID],
		})
	}
	writeJSON(w, map[string]any{"briefs": rows})
}

// A draft cannot name more decisions than the collector accepts.
const briefMaxAnswers = 100

func (s *Server) briefDoc(w http.ResponseWriter, r *http.Request) (*chat.Brief, bool) {
	if !s.chat.Available() {
		http.Error(w, "briefs are unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return nil, false
	}
	id := r.PathValue("id")
	if !briefIDRE.MatchString(id) {
		http.Error(w, "the name of a brief is lowercase letters, digits and dashes", http.StatusBadRequest)
		return nil, false
	}
	doc, err := s.chat.BriefOf(r.Context(), id)
	if err != nil {
		briefFail(w, err)
		return nil, false
	}
	if !doc.DecisionForm() {
		http.Error(w, "this brief's format is not supported: publish a task with decisions", http.StatusUnprocessableEntity)
		return nil, false
	}
	return doc, true
}

func (s *Server) apiBrief(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.briefDoc(w, r)
	if !ok {
		return
	}
	// A brief is readable with no database behind it: the document lives on the
	// host, and only the answers do not. Refusing the whole screen because the
	// draft is unavailable would hide what is still there.
	draft := emptyBriefDraft()
	if s.db != nil {
		got, err := s.db.BriefDraftOf(r.Context(), doc.ID, doc.Born())
		if err != nil {
			log.Printf("the draft of brief %s was not read: %v", doc.ID, err)
		} else {
			draft = got
			if draft.DecisionAnswers == nil {
				draft.DecisionAnswers = emptyBriefDraft().DecisionAnswers
			}
			if kept, err := cleanBriefDecisions(doc, *draft.DecisionAnswers); err == nil {
				draft.DecisionAnswers = &kept
			}
		}
	}
	writeJSON(w, map[string]any{
		"brief": doc,
		"draft": draft,
		"reply": briefReply(doc, draft),
	})
}

func (s *Server) apiBriefDraft(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.briefDoc(w, r)
	if !ok {
		return
	}
	var body struct {
		Answers json.RawMessage `json:"answers"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "the draft did not parse: "+err.Error(), http.StatusBadRequest)
		return
	}
	var answers store.BriefDecisions
	decoder = json.NewDecoder(strings.NewReader(string(body.Answers)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&answers); err != nil {
		http.Error(w, "the decisions did not parse: "+err.Error(), http.StatusBadRequest)
		return
	}
	answers, err := cleanBriefDecisions(doc, answers)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	draft := store.BriefDraft{DecisionAnswers: &answers}
	if s.db == nil {
		http.Error(w, "the draft cannot be saved: the database is not configured", http.StatusServiceUnavailable)
		return
	}
	// A brief whose answers have gone into a session is settled. Saving over it
	// would leave the panel showing one set of answers while the session holds
	// another, and the screen that locks the fields is not where that is
	// decided: a request does not have to come from that screen.
	if was, err := s.db.BriefDraftOf(r.Context(), doc.ID, doc.Born()); err == nil && was.SentAt != nil {
		http.Error(w, "the answers of this brief have already gone into the session: it is read from here on",
			http.StatusConflict)
		return
	}
	err = s.db.SaveBriefDecisions(r.Context(), doc.ID, doc.Born(), answers)
	if err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, store.ErrBriefSent) {
			code = http.StatusConflict
		}
		http.Error(w, "the draft was not saved: "+err.Error(), code)
		return
	}
	if saved, err := s.db.BriefDraftOf(r.Context(), doc.ID, doc.Born()); err == nil {
		draft = saved
	}

	writeJSON(w, map[string]any{"draft": draft, "reply": briefReply(doc, draft)})
}

// apiBriefDrop takes a brief off the shelf of the host and the answers with it.
//
// The person reading the panel removes what they are looking at; a session asks
// through the publisher and names the directory it works in, which is where the
// rule about its own documents is kept.
func (s *Server) apiBriefDrop(w http.ResponseWriter, r *http.Request) {
	if !s.chat.Available() {
		http.Error(w, "briefs are unavailable: the collector socket is not mounted", http.StatusServiceUnavailable)
		return
	}
	id := r.PathValue("id")
	if !briefIDRE.MatchString(id) {
		http.Error(w, "the name of a brief is lowercase letters, digits and dashes", http.StatusBadRequest)
		return
	}
	if err := s.dropBrief(r.Context(), id); err != nil {
		briefFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "dropped": id})
}

func (s *Server) dropBrief(ctx context.Context, id string) error {
	if err := s.chat.DropBriefOf(ctx, id, ""); err != nil {
		return err
	}
	// The document is gone; the answers to it go too, and a database that is
	// down does not make the removal a failure — the brief is off the shelf.
	if s.db != nil {
		if err := s.db.DropBriefDraft(ctx, id); err != nil {
			log.Printf("the brief %s is removed, its draft is not: %v", id, err)
		}
	}
	return nil
}
