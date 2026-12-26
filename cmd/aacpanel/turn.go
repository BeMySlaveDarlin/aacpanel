package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/host"
	"aacpanel/internal/question"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

func (s *Server) apiTurn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Conversation string   `json:"conversation"`
		Session      string   `json:"session"`
		Message      string   `json:"message"`
		Text         string   `json:"text"`
		Asked        []string `json:"asked"`
		Human        string   `json:"human"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || !uuidRE.MatchString(body.Conversation) || !uuidRE.MatchString(body.Message) || strings.TrimSpace(body.Text) == "" {
		http.Error(w, "a turn needs its conversation, message id and text", http.StatusBadRequest)
		return
	}
	// The card is told to the hook that caused it alone: it leaves the session
	// a word of it, and a repeated Stop has nothing to add.
	var card map[string]string
	answer := func(what, action string, block bool) {
		out := map[string]any{"question": what, "action": action, "block": block}
		if card != nil {
			out["card"] = card
		}
		writeJSON(w, out)
	}
	if s.db == nil || s.host == nil {
		answer("", "", false)
		return
	}
	live, ok := s.host.LiveSessionOf(body.Conversation)
	if !ok || live.Outside || live.Name != body.Session || !question.QuestionCheckEnabled(live.Agent) {
		answer("", "", false)
		return
	}
	isClaude := live.Agent != schema.AgentCodex && live.Agent != schema.AgentAgy
	if !question.Candidate(body.Text) || !s.pushPrefs(r.Context()).ClassifyQuestions() {
		answer("", "", false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), question.CheckTimeout)
	defer cancel()
	claimed, err := s.db.ClaimTurnQuestion(ctx, body.Conversation, body.Message)
	if err != nil {
		answer("", "", false)
		return
	}
	if claimed {
		verdict := "error"
		form := question.Verdict{Questions: []question.Question{}}
		// The questions the conversation already asked through a form come
		// newest first; a hook that sends none leaves the classifier as before.
		var asked []string
		for _, line := range body.Asked {
			if len(asked) == question.AskedMax {
				break
			}
			if line = question.Line(line, question.AskedLine); line != "" {
				asked = append(asked, line)
			}
		}
		if s.exec != nil {
			if got, err := s.exec.Question(ctx, live.Name, live.SessionID, body.Text, question.Tail(body.Human, question.HumanMax), asked); err == nil {
				form, verdict = got, "no"
				if len(got.Questions) > 0 {
					verdict = "yes"
				} else if isClaude && got.Action != "" {
					var settled bool
					if card, settled = s.draftCard(ctx, live, body.Message, body.Text, question.Tail(body.Human, question.HumanMax), got.Action); settled {
						form.Action = ""
					}
				}
			}
		}
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err := s.db.SetQuestionVerdict(save, body.Conversation, body.Message, verdict, form); err != nil {
			log.Printf("the turn verdict was not kept: %v", err)
			answer("", "", false)
			return
		}
	}
	var v store.QuestionVerdict
	// Concurrent Stops share the same verdict and must wait for its owner.
	for {
		verdicts, err := s.db.QuestionVerdicts(ctx, []string{body.Conversation})
		if err != nil {
			answer("", "", false)
			return
		}
		v = verdicts[body.Conversation][body.Message]
		if v.Verdict != "pending" {
			break
		}
		select {
		case <-ctx.Done():
			answer("", "", false)
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if v.Verdict != "yes" && v.Verdict != "no" {
		answer("", "", false)
		return
	}
	if len(v.Questions) > 0 {
		// The hook names the question it refuses; a verdict without a summary
		// names it by its first question rather than letting the turn end.
		what := v.What
		if strings.TrimSpace(what) == "" {
			what = v.Questions[0].Question
		}
		answer(what, v.Action, true)
		return
	}
	block := false
	if isClaude && v.Action != "" {
		acts, err := s.db.OpenActs(ctx, []string{body.Conversation})
		if err != nil {
			answer("", v.Action, false)
			return
		}
		block = true
		for _, row := range acts {
			if row.Kind == "do" {
				block = false
				break
			}
		}
	}
	if !isClaude {
		answer("", "", false)
		return
	}
	answer("", v.Action, block)
}

// draftCard spares the session a turn spent on putting its own words into a
// request: a cheap model writes the card, and the panel puts it into the feed.
// settled says the step needs nothing more of the session — its card is up, or
// one stood already. Anything else, a failure and a lack of time among them,
// leaves the step to the session, which the hook then holds as before.
func (s *Server) draftCard(ctx context.Context, live host.LiveSession, message, text, human, step string) (card map[string]string, settled bool) {
	rows, err := s.db.StandingCards(ctx, live.SessionID)
	if err != nil {
		log.Printf("the open cards: %v", err)
		return nil, false
	}
	in := personrequest.DraftInput{Action: step}
	for _, row := range rows {
		if row.Conversation == live.SessionID {
			return nil, false
		}
		one := personrequest.Standing{Session: row.Session, Title: row.Title, Steps: []string{}}
		for _, st := range row.Body.Chain {
			one.Steps = append(one.Steps, question.Line(st.Text, personrequest.StandingMax))
		}
		in.Cards = append(in.Cards, one)
	}
	draft, err := s.exec.DraftCard(ctx, live.Name, live.SessionID, text, human, in)
	if err != nil {
		log.Printf("the card of a step was not drafted: %v", err)
		return nil, false
	}
	if draft.Verdict != personrequest.DraftCard {
		return nil, draft.Verdict == personrequest.DraftNone
	}
	blocking := false
	row, err := s.putAct(ctx, live, act.Input{Kind: "do", Title: draft.Title, Blocking: &blocking,
		Body: act.Body{Chain: draft.Steps, Source: act.SourcePanel, Message: message}})
	if err != nil {
		log.Printf("the drafted card was not put into the feed: %v", err)
		return nil, false
	}
	return map[string]string{"id": row.ID, "title": row.Title}, true
}
