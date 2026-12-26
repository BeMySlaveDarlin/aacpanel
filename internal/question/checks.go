package question

import "time"

// Model names, threshold, timeout and per-agent rollout switches for turn
// ending checks (prose questions and idle checklists).
const (
	ClaudeQuestionModel  = "sonnet"
	ClaudeChecklistModel = "haiku"
	CodexCheckModel      = "gpt-6-luna"
	CodexCheckEffort     = "low"
	AgyCheckModel        = "gemini-4-hydrogen"
	AgyCheckEffort       = "low"

	// Codex and Gemini report confidence >= 0.8 on verdicts, so this shared threshold does not filter them further.
	ChecklistConfidence = 0.7
	CheckTimeout        = 14 * time.Second

	CodexQuestionEnabled  = true
	CodexChecklistEnabled = false
	AgyQuestionEnabled    = true
	AgyChecklistEnabled   = true
)

// Package variables mirror the compile-time switches so tests can enable and
// restore individual checks without rebuilding.
var (
	CheckCodexQuestion  = CodexQuestionEnabled
	CheckCodexChecklist = CodexChecklistEnabled
	CheckAgyQuestion    = AgyQuestionEnabled
	CheckAgyChecklist   = AgyChecklistEnabled
)

// CheckModel returns the model and effort used for a turn-ending check on agent.
func CheckModel(agent string, checklist bool) (model, effort string) {
	switch agent {
	case "codex":
		return CodexCheckModel, CodexCheckEffort
	case "agy":
		return AgyCheckModel, AgyCheckEffort
	default:
		if checklist {
			return ClaudeChecklistModel, ""
		}
		return ClaudeQuestionModel, ""
	}
}

// QuestionCheckEnabled reports whether prose-question classification runs for agent.
func QuestionCheckEnabled(agent string) bool {
	switch agent {
	case "codex":
		return CheckCodexQuestion
	case "agy":
		return CheckAgyQuestion
	default:
		return true
	}
}

// ChecklistCheckEnabled reports whether idle checklist review runs for agent.
func ChecklistCheckEnabled(agent string) bool {
	switch agent {
	case "codex":
		return CheckCodexChecklist
	case "agy":
		return CheckAgyChecklist
	default:
		return true
	}
}
