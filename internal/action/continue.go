package action

import (
	"strings"
	"time"
)

// InterruptCause names why an interrupted conversation is asked to continue.
type InterruptCause string

const (
	InterruptReboot  InterruptCause = "reboot"
	InterruptRestart InterruptCause = "restart"
)

// Interruption describes what a session was doing when a host shutdown or
// panel restart ended its process.
type Interruption struct {
	Cause         InterruptCause
	At            time.Time
	Busy          bool
	ActiveStep    string
	Work          []string
	ShutdownSaved *bool
}

// ContinuationMessage formats the panel message sent to a resumed conversation
// after a host shutdown or same-conversation restart interrupted work.
func ContinuationMessage(in Interruption) string {
	from := PanelSessionRestart
	if in.Cause == InterruptReboot {
		from = PanelRebootRecovery
	}
	when := ""
	if !in.At.IsZero() {
		when = " at " + in.At.Local().Format("15:04 (UTC-07:00)")
	}
	step := strings.TrimSpace(in.ActiveStep)
	var work []string
	seen := map[string]bool{}
	for _, w := range in.Work {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		work = append(work, w)
	}

	var lines []string
	var closing string
	switch {
	case in.Cause == InterruptReboot && in.ShutdownSaved != nil && *in.ShutdownSaved:
		lines = append(lines, "This session saved its state before the planned host shutdown"+when+".")
		closing = "Check your saved notes and continue from where you stopped."
	case in.Cause == InterruptReboot && in.ShutdownSaved != nil && !*in.ShutdownSaved:
		if in.Busy {
			lines = append(lines, "The planned host shutdown interrupted this session mid-turn"+when+" before it finished saving.")
		} else {
			lines = append(lines, "The planned host shutdown stopped this session"+when+" before it finished saving.")
		}
		closing = "Check the state and continue from where you stopped."
	case in.Cause == InterruptReboot:
		if in.Busy {
			lines = append(lines, "This session was interrupted mid-turn by a host shutdown"+when+".")
		} else {
			lines = append(lines, "This session was interrupted by a host shutdown"+when+" while background work was running.")
		}
		closing = "Check the state and continue from where you stopped."
	default:
		if in.Busy {
			lines = append(lines, "This session was interrupted mid-turn by a panel restart"+when+".")
		} else {
			lines = append(lines, "This session was interrupted by a panel restart"+when+" while background work was running.")
		}
		closing = "Check the state and continue from where you stopped."
	}

	if step != "" {
		lines = append(lines, "Active checklist step: "+step+".")
	}
	if len(work) > 0 {
		lines = append(lines, "Running in the background: "+strings.Join(work, ", ")+" — those processes are gone and their results are lost.")
	}
	lines = append(lines, closing)
	return PanelMessage(from, strings.Join(lines, "\n"))
}
