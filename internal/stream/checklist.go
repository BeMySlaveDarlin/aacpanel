package stream

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/question"
)

//go:embed prompt-idle-v2.txt
var checklistPrompt string

// ChecklistPrompt returns the reviewed system prompt for idle checklist review.
func ChecklistPrompt() string { return checklistPrompt }

// ParseChecklistReply parses a model's raw text reply, stripping a single outer
// Markdown code fence when the model wraps its JSON object in one.
func ParseChecklistReply(text string) (action.ChecklistVerdict, error) {
	return action.ParseChecklistVerdict(unwrapJSONFence(text))
}

func ClassifyChecklist(ctx context.Context, probe Probe, input action.ChecklistInput) (action.ChecklistVerdict, error) {
	ctx, cancel := context.WithTimeout(ctx, question.CheckTimeout)
	defer cancel()
	args := []string{"-p", "--output-format", "json", "--model", question.ClaudeChecklistModel, "--no-session-persistence",
		"--strict-mcp-config", "--setting-sources", "project", "--max-turns", "1", "--tools", "",
		"--system-prompt", checklistPrompt}
	cmd := probe.command(ctx, args...)
	body, err := json.Marshal(input)
	if err != nil {
		return action.ChecklistVerdict{}, err
	}
	cmd.Stdin = bytes.NewReader(body)
	raw, err := cmd.Output()
	if err != nil {
		return action.ChecklistVerdict{}, fmt.Errorf("the checklist classifier did not answer: %w", err)
	}
	var reply struct {
		Result string `json:"result"`
		Error  bool   `json:"is_error"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Error {
		return action.ChecklistVerdict{}, errors.New("the checklist classifier returned no verdict")
	}
	return action.ParseChecklistVerdict([]byte(reply.Result))
}
