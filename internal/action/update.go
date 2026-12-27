package action

import "time"

// Timeout leaves enough time for a package download without lengthening session actions.
func Timeout(kind Kind, ordinary time.Duration) time.Duration {
	if kind == TaskSummary {
		return 130 * time.Second
	}
	if kind == SessionReset && ordinary < 120*time.Second {
		return 120 * time.Second
	}
	// A history of gigabytes is copied and read back before the map commits.
	if kind == ProjectMove {
		return 5 * time.Minute
	}
	if kind == CodexUpdate || kind == ClaudeUpdate {
		return 15 * time.Minute
	}
	return ordinary
}
