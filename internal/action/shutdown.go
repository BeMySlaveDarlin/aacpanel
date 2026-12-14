package action

import (
	"fmt"
	"time"
)

const (
	DefaultShutdownMinutes = 5
	MinShutdownMinutes     = 1
	MaxShutdownMinutes     = 60
)

// Shutdown configures a planned host shutdown sweep coordinated by the service.
// Minutes defaults to 5 when omitted (0). Wait blocks the HTTP call until every
// live session calls session_ready or the deadline arrives. Cancel aborts an
// active shutdown sweep without changing the census.
type Shutdown struct {
	Minutes int  `json:"minutes,omitempty"`
	Wait    bool `json:"wait,omitempty"`
	Cancel  bool `json:"cancel,omitempty"`
}

// Validate checks Shutdown parameters and returns the countdown duration.
func (s Shutdown) Validate() (time.Duration, error) {
	if s.Cancel {
		if s.Minutes != 0 || s.Wait {
			return 0, badRequest("cancelling a host shutdown takes neither minutes nor wait")
		}
		return 0, nil
	}
	minutes := s.Minutes
	if minutes == 0 {
		minutes = DefaultShutdownMinutes
	}
	if minutes < MinShutdownMinutes || minutes > MaxShutdownMinutes {
		return 0, badRequest("a host shutdown takes between %d and %d minutes", MinShutdownMinutes, MaxShutdownMinutes)
	}
	return time.Duration(minutes) * time.Minute, nil
}

// ShutdownMessage formats the initial panel notice sent to all active sessions
// when a planned host shutdown begins.
func ShutdownMessage(deadline time.Time, minutes int) string {
	unit := "minutes"
	if minutes == 1 {
		unit = "minute"
	}
	when := deadline.Local().Format("15:04 (UTC-07:00)")
	text := fmt.Sprintf("Host shutdown in %d %s (at %s). Start no new work, background included. "+
		"Save your notes, update the task registry and save a handoff using the project's finalize skill if it has one, "+
		"and commit completed work. Cleanly stop your background commands, agents, workflows and panel observers. "+
		"Then call session_ready (mcp__aacpanel__session_ready), optionally with intent, and end the turn and wait. "+
		"Do not close or restart this session yourself.", minutes, unit, when)
	return panelMessage(PanelHostShutdown, text, deadline.Local().Format(time.RFC3339))
}

// ShutdownFinalWarningMessage formats the urgent panel notice delivered right
// after interrupting a busy session one minute before the shutdown deadline.
func ShutdownFinalWarningMessage(deadline time.Time) string {
	when := deadline.Local().Format("15:04 (UTC-07:00)")
	text := fmt.Sprintf("Your turn was interrupted because the host is shutting down at %s (about one minute left) "+
		"and this session has not called session_ready yet. Save your notes and handoff immediately, stop any remaining "+
		"background work, call session_ready (mcp__aacpanel__session_ready) now, and end the turn.", when)
	return panelMessage(PanelHostShutdown, text, deadline.Local().Format(time.RFC3339))
}
