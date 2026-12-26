package action

import (
	"context"
	"errors"
	"strings"

	"aacpanel/internal/question"
	personrequest "aacpanel/internal/request"
)

// AskDraft drafts the card of a step an agent asked the person in prose to
// take, in its session's contour. It never resumes or writes to the session.
const AskDraft = "act.draft"

type CardDrafter interface {
	DraftCard(ctx context.Context, target, conversation, text, human string, in personrequest.DraftInput) (personrequest.Draft, error)
}

func validateDraft(r Request) error {
	if !safeUUID(r.Conversation) || r.Draft == nil || strings.TrimSpace(r.Text) == "" || len([]rune(r.Text)) > TextMax {
		return badRequest("a draft of a card needs its conversation, its ground and a message of at most %d characters", TextMax)
	}
	if len(r.History) != 0 || r.Part != "" || len(r.AlreadyAsked) != 0 {
		return badRequest("a draft of a card carries no history, screen or questions")
	}
	if len([]rune(r.Human)) > question.HumanMax {
		return badRequest("what the person said carries at most %d characters", question.HumanMax)
	}
	if strings.TrimSpace(r.Draft.Action) == "" || len(r.Draft.Cards) > personrequest.DraftCardsMax {
		return badRequest("a draft of a card needs the step and at most %d open cards", personrequest.DraftCardsMax)
	}
	return nil
}

func (c *Client) DraftCard(ctx context.Context, target, conversation, text, human string, in personrequest.DraftInput) (personrequest.Draft, error) {
	resp, err := c.Do(ctx, Request{Ask: AskDraft, Target: target, Conversation: conversation, Text: text, Human: human, Draft: &in})
	if err != nil {
		return personrequest.Draft{}, err
	}
	if !resp.OK {
		return personrequest.Draft{}, errors.New(resp.Error)
	}
	if resp.Draft == nil {
		return personrequest.Draft{}, errors.New("the executor answered without a draft")
	}
	return *resp.Draft, nil
}
