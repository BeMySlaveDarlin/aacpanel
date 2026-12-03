package action

import (
	"context"
	"errors"
	"strings"

	"aacpanel/internal/question"
)

// AskQuestion classifies a completed assistant message in its session's
// contour. It never resumes or sends input to the session itself.
const AskQuestion = "question"

type QuestionAsker interface {
	Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (question.Verdict, error)
}

func validateQuestion(r Request) error {
	if !safeUUID(r.Conversation) || strings.TrimSpace(r.Text) == "" || len([]rune(r.Text)) > TextMax {
		return badRequest("question classification needs a conversation and a message of at most %d characters", TextMax)
	}
	if len(r.History) != 0 || r.Part != "" {
		return badRequest("question classification carries no history or settings screen")
	}
	if len([]rune(r.Human)) > question.HumanMax {
		return badRequest("what the person said carries at most %d characters", question.HumanMax)
	}
	if len(r.AlreadyAsked) > 12 {
		return badRequest("question classification carries at most 12 open questions")
	}
	for _, text := range r.AlreadyAsked {
		if len([]rune(text)) > 200 {
			return badRequest("an open question carries at most 200 characters")
		}
	}
	return nil
}

func (c *Client) Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (question.Verdict, error) {
	resp, err := c.Do(ctx, Request{Ask: AskQuestion, Target: target, Conversation: conversation, Text: text, Human: human, AlreadyAsked: alreadyAsked})
	if err != nil {
		return question.Verdict{}, err
	}
	if !resp.OK {
		return question.Verdict{}, errors.New(resp.Error)
	}
	if resp.Question == nil {
		return question.Verdict{}, errors.New("the executor answered without a question verdict")
	}
	return *resp.Question, nil
}
