package action

import (
	"context"
	"fmt"
)

const (
	AskOpening = "session.opening"
	AskChild   = "session.child"
)

// Opening names the conversation that opened a child, independently of the
// grouping on the screen. Letters says its live session can receive mail.
type Opening struct {
	Name         string `json:"name"`
	Conversation string `json:"conversation"`
	Letters      bool   `json:"letters"`
}

type OpeningAsker interface {
	Opening(context.Context, string, string) (*Opening, error)
}

func (c *Client) Opening(ctx context.Context, target, conversation string) (*Opening, error) {
	resp, err := c.Do(ctx, Request{Ask: AskOpening, Target: target, Conversation: conversation})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Opening, nil
}

// ChildAsker verifies on the host that caller opened target through
// session_open and returns target's live conversation id.
type ChildAsker interface {
	CheckChild(ctx context.Context, target, caller string) (string, error)
}

func (c *Client) CheckChild(ctx context.Context, target, caller string) (string, error) {
	resp, err := c.Do(ctx, Request{Ask: AskChild, Target: target, Caller: caller})
	if err != nil {
		return "", err
	}
	if !resp.OK {
		return "", fmt.Errorf("%s", resp.Error)
	}
	if !safeUUID(resp.Conversation) {
		return "", fmt.Errorf("the executor did not confirm the child's conversation")
	}
	return resp.Conversation, nil
}
