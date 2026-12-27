package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/host"
	"aacpanel/internal/store"
)

func emptyBriefDraft() store.BriefDraft {
	return store.BriefDraft{DecisionAnswers: &store.BriefDecisions{Decisions: map[string]store.BriefAnswer{}}}
}

func cleanBriefDecisions(doc *chat.Brief, raw store.BriefDecisions) (store.BriefDecisions, error) {
	if len(raw.Decisions) > briefMaxAnswers {
		return raw, fmt.Errorf("a draft holds at most %d decisions", briefMaxAnswers)
	}
	if len([]rune(raw.Note)) > 4000 {
		return raw, errors.New("the task note is longer than 4000 characters")
	}
	known := make(map[string]chat.BriefDecision, len(doc.Decisions))
	for i, d := range doc.Decisions {
		if d.ID == "" {
			d.ID = strconv.Itoa(i + 1)
		}
		known[d.ID] = d
	}
	out := store.BriefDecisions{Decisions: map[string]store.BriefAnswer{}, Note: strings.TrimSpace(raw.Note)}
	for id, a := range raw.Decisions {
		// A reissue keeps the answers but may take decisions and options away;
		// what the document no longer holds is dropped, or the brief could
		// never be saved or sent again.
		d, ok := known[id]
		if !ok {
			continue
		}
		if len([]rune(a.Note)) > 2000 {
			return raw, fmt.Errorf("the note under decision %s is longer than 2000 characters", id)
		}
		keys := map[string]bool{}
		for _, o := range d.Options {
			keys[o.Key] = true
		}
		picks := make([]string, 0, len(a.Picks))
		seen := map[string]bool{}
		for _, pick := range a.Picks {
			if !keys[pick] {
				continue
			}
			if seen[pick] {
				return raw, fmt.Errorf("decision %s: %q is picked twice", id, pick)
			}
			seen[pick] = true
			picks = append(picks, pick)
		}
		if !d.Multi && len(picks) > 1 {
			return raw, fmt.Errorf("decision %s carries more picks than it allows", id)
		}
		a.Picks = picks
		a.Note = strings.TrimSpace(a.Note)
		out.Decisions[id] = a
	}
	return out, nil
}

func briefReply(doc *chat.Brief, draft store.BriefDraft) string {
	answers := store.BriefDecisions{}
	if draft.DecisionAnswers != nil {
		answers = *draft.DecisionAnswers
	}
	done := 0
	for i, d := range doc.Decisions {
		id := d.ID
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		if len(answers.Decisions[id].Picks) > 0 {
			done++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The person decided brief %q (%s): %d of %d decided.\n", doc.Title, doc.ID, done, len(doc.Decisions))
	for i, d := range doc.Decisions {
		id := d.ID
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		a := answers.Decisions[id]
		fmt.Fprintf(&b, "%d. %s\n", i+1, d.Title)
		if len(a.Picks) == 0 {
			b.WriteString("   no answer\n")
		} else {
			picks := map[string]bool{}
			for _, key := range a.Picks {
				picks[key] = true
			}
			var labels, recommended []string
			same := true
			for _, o := range d.Options {
				if picks[o.Key] {
					labels = append(labels, o.Label)
				}
				if o.Recommended {
					recommended = append(recommended, o.Label)
				}
				if picks[o.Key] != o.Recommended {
					same = false
				}
			}
			verdict := "recommended"
			if !same {
				verdict = "changed; recommended: " + strings.Join(recommended, ", ")
			}
			fmt.Fprintf(&b, "   picked: %s (%s)\n", strings.Join(labels, ", "), verdict)
		}
		if note := strings.TrimSpace(a.Note); note != "" {
			fmt.Fprintf(&b, "   note: %s\n", note)
		}
	}
	if note := strings.TrimSpace(answers.Note); note != "" {
		fmt.Fprintf(&b, "Note: %s\n", note)
	}
	return b.String()
}

// briefDismissal is what a session hears of a brief the person put away with
// no decisions made, and the notes they had typed into it by then.
func briefDismissal(doc *chat.Brief, answers store.BriefDecisions) string {
	text := fmt.Sprintf("The person dismissed the brief %q (%s): no decisions were made. They will answer in the conversation.", doc.Title, doc.ID)
	var notes []string
	for i, d := range doc.Decisions {
		if note := answers.Decisions[cmp.Or(d.ID, strconv.Itoa(i+1))].Note; note != "" {
			notes = append(notes, fmt.Sprintf("%d. %s: %s", i+1, d.Title, note))
		}
	}
	if answers.Note != "" {
		notes = append(notes, answers.Note)
	}
	if len(notes) > 0 {
		text += "\n\nTheir note:\n" + strings.Join(notes, "\n")
	}
	return text
}

func briefMessageID(doc *chat.Brief) string { return briefLetterID("brief", doc) }

// briefLetterID names a letter about one publication of a brief, so one sent
// again is the same letter and not another.
func briefLetterID(what string, doc *chat.Brief) string {
	sum := sha256.Sum256([]byte(what + ":" + doc.ID + ":" + doc.Born()))
	return act.MessageID(hex.EncodeToString(sum[:16]))
}

func (s *Server) briefTarget(doc *chat.Brief) string {
	if s.host == nil {
		return ""
	}
	raw, err := s.host.Raw()
	if err != nil {
		return ""
	}
	var snapshot struct {
		Sessions []host.LiveSession `json:"sessions"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return ""
	}
	for _, live := range snapshot.Sessions {
		if !live.Outside && live.Name != "" && live.SessionID == doc.SessionID {
			return live.Name
		}
	}
	for _, live := range snapshot.Sessions {
		if !live.Outside && live.Name != "" && doc.CWD != "" && live.CWD == doc.CWD {
			return live.Name
		}
	}
	return ""
}

// lockBrief holds the draft of a brief not sent yet while its letter goes out,
// with the answers the document still knows. A draft it cannot hold has the
// reason written as the answer.
func (s *Server) lockBrief(ctx context.Context, w http.ResponseWriter, doc *chat.Brief) (*store.BriefSend, bool) {
	if s.db == nil {
		http.Error(w, "the brief cannot be settled: the database is not configured", http.StatusServiceUnavailable)
		return nil, false
	}
	lease, err := s.db.LockBrief(ctx, doc.ID, doc.Born())
	if err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, store.ErrBriefSent) {
			code = http.StatusConflict
		}
		http.Error(w, err.Error(), code)
		return nil, false
	}
	answers := store.BriefDecisions{}
	if lease.Draft.DecisionAnswers != nil {
		answers = *lease.Draft.DecisionAnswers
	}
	answers, err = cleanBriefDecisions(doc, answers)
	if err != nil {
		lease.Close(ctx)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	lease.Draft.DecisionAnswers = &answers
	return lease, true
}

// mailBrief sends a letter about a brief through the session.send gate and its
// journal. A letter not delivered has its refusal written as the answer.
func (s *Server) mailBrief(ctx context.Context, w http.ResponseWriter, r *http.Request, target, text, id string) bool {
	raw, err := json.Marshal(map[string]any{"kind": action.SessionSend, "target": target,
		"params": map[string]any{"text": text, "messageId": id}})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	inner := r.Clone(ctx)
	inner.Body = io.NopCloser(bytes.NewReader(raw))
	delivery := &actionReply{header: make(http.Header)}
	s.runAction(delivery, inner, false)
	if delivery.status != http.StatusOK {
		copyClaimReply(w, delivery)
		return false
	}
	return true
}

func (s *Server) apiBriefSend(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.briefDoc(w, r)
	if !ok {
		return
	}
	// A closing tab must not release the row while the executor accepts mail.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout+5*time.Second)
	defer cancel()
	lease, ok := s.lockBrief(ctx, w, doc)
	if !ok {
		return
	}
	defer lease.Close(ctx)
	if lease.Draft.Decided() == 0 {
		http.Error(w, "decide at least one decision before sending", http.StatusBadRequest)
		return
	}
	target := s.briefTarget(doc)
	if target == "" {
		http.Error(w, "the author is not running and no live session works in this brief's directory", http.StatusConflict)
		return
	}
	text := briefReply(doc, lease.Draft)
	if !s.mailBrief(ctx, w, r, target, text, briefMessageID(doc)) {
		return
	}
	if err := lease.Finish(ctx); err != nil {
		http.Error(w, "the decisions were delivered but their mark was not saved: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "draft": lease.Draft, "reply": text})
}

// apiBriefDismiss tells the session the person dismissed its brief and takes
// the document off the shelf. With nobody left to tell, the brief goes all the
// same and the answer says so. A brief that could not be taken off stays with
// the mark that its session was told, and dismissing it again only removes it.
func (s *Server) apiBriefDismiss(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.briefDoc(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), execTimeout+5*time.Second)
	defer cancel()
	lease, ok := s.lockBrief(ctx, w, doc)
	if !ok {
		return
	}
	defer lease.Close(ctx)
	told := lease.Dismissed
	if target := s.briefTarget(doc); !told && target != "" {
		if !s.mailBrief(ctx, w, r, target, briefDismissal(doc, *lease.Draft.DecisionAnswers), briefLetterID("brief-dismissed", doc)) {
			return
		}
		told = true
		if err := lease.Dismiss(ctx); err != nil {
			log.Printf("the session was told that brief %s is dismissed, the mark was not saved: %v", doc.ID, err)
		}
	}
	// The removal takes the row of the draft, which the lease still holds.
	lease.Close(ctx)
	if err := s.dropBrief(ctx, doc.ID); err != nil {
		said := "the brief was not removed: "
		if told {
			said = "the session was told, but the brief was not removed — dismiss it again: "
		}
		http.Error(w, said+err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "dropped": doc.ID, "told": told})
}
