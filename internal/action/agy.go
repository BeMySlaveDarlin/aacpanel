package action

import (
	"context"
	"regexp"
)

// AskAgyModels asks for the Gemini models agy offers on this host.
const AskAgyModels = "agy.models"

// ResumeAgy is the agent of a resume or restart that targets an agy (Gemini)
// session.
const ResumeAgy = "agy"

// AgyModelsAsker is an executor that knows the Gemini models agy offers.
type AgyModelsAsker interface {
	AgyModels(ctx context.Context) ([]CodexModel, error)
}

// AgyCommands are the slash commands an agy session takes from the panel.
var AgyCommands = map[string]bool{
	"compact": true,
}

// AgyModes are the unified permission stops a person picks for an agy session:
// planning first, asking before actions, accepting edits in the project, or
// acting automatically.
var AgyModes = []string{"plan", "ask", "acceptEdits", "auto"}

// agyModel is the shape of a Gemini model identifier accepted by session.set.
var agyModel = regexp.MustCompile(`^gemini-[a-z0-9][a-z0-9._-]{0,72}$`)
