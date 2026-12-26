package request

import (
	"encoding/json"
	"errors"
	"strings"
)

// How a draft of a card for the person's hands ended: a card to put into the
// feed, no card because one stands or another session leads the step, or the
// step left to the agent, which knows what its message does not say.
const (
	DraftCard  = "card"
	DraftNone  = "none"
	DraftAgent = "agent"
)

// Standing is a card already open in the feeds of the contour, as the draft is
// told of it: without them it would put the same step before the person twice.
type Standing struct {
	Session string   `json:"session"`
	Own     bool     `json:"own"`
	Title   string   `json:"title"`
	Steps   []string `json:"steps"`
}

// DraftInput is what a card is drafted from: the agent's message, the line the
// turn check read out of it, what the person said before, and the open cards.
type DraftInput struct {
	Action string     `json:"action"`
	Cards  []Standing `json:"cards,omitempty"`
}

const (
	DraftCardsMax = 40
	StandingMax   = 160
)

type Draft struct {
	Verdict string `json:"verdict"`
	Title   string `json:"title,omitempty"`
	Steps   []Step `json:"steps,omitempty"`
}

// ParseDraft reads the answer of the model that drafts the card for message.
// A command gets a Run button, so it is taken only when message holds it
// character for character: one the model wrote, completed or fixed leaves the
// step to the agent, as does any card the panel would refuse. No card is an
// answer only on the two grounds that lose nothing; a doubt goes to the agent.
func ParseDraft(raw []byte, message string) (Draft, error) {
	var in struct {
		Verdict string `json:"verdict"`
		Ground  string `json:"ground"`
		Title   string `json:"title"`
		Steps   []struct {
			Who     string `json:"who"`
			Text    string `json:"text"`
			Command string `json:"command"`
		} `json:"steps"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return Draft{}, errors.New("the draft of the card did not parse")
	}
	left := Draft{Verdict: DraftAgent}
	switch in.Verdict {
	case DraftAgent:
		return left, nil
	case DraftNone:
		if in.Ground == "duplicate" || in.Ground == "led" {
			return Draft{Verdict: DraftNone}, nil
		}
		return left, nil
	case DraftCard:
	default:
		return Draft{}, errors.New("the draft of the card has no verdict")
	}
	blocking := false
	card := Input{Title: strings.TrimSpace(in.Title), Blocking: &blocking}
	for _, s := range in.Steps {
		step := Step{Who: s.Who, Text: strings.TrimSpace(s.Text), Command: strings.TrimSpace(s.Command)}
		if step.Command != "" && !strings.Contains(message, step.Command) {
			return left, nil
		}
		card.Steps = append(card.Steps, step)
	}
	if card.Validate() != nil {
		return left, nil
	}
	return Draft{Verdict: DraftCard, Title: card.Title, Steps: card.Steps}, nil
}
