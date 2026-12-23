package action

import (
	"strings"
	"testing"
	"time"
)

func TestIsPanelMessage(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"envelope", PanelMessage(PanelRebootRecovery, "continue"), true},
		{"padded", " \n" + PanelMessage(PanelSessionRestart, "hi") + "\t ", true},
		{"plain", "continue", false},
		{"empty", "", false},
		{"unclosed", "<panel-message from=\"x\">hi", false},
		{"trailing", "<panel-message from=\"x\">a</panel-message> trailing", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPanelMessage(tc.text); got != tc.want {
				t.Errorf("IsPanelMessage(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestPanelOpeningWrapsWordsOnceAndLeavesNothingEmpty(t *testing.T) {
	wrapped := PanelMessage(PanelSessionRestart, "Run the suite")
	cases := []struct {
		name, text, want string
	}{
		{"words", "Run the suite", PanelMessage(PanelContextRestart, "Run the suite")},
		{"empty", "", ""},
		{"blank", " \n\t", " \n\t"},
		{"already wrapped", wrapped, wrapped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PanelOpening(PanelContextRestart, tc.text); got != tc.want {
				t.Errorf("PanelOpening(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestPanelWordsAreWhatTheEnvelopeHolds(t *testing.T) {
	words := "Continue from the handoff.\nThen run the suite."
	if got := PanelWords(" " + PanelMessage(PanelContextRestart, words) + "\n"); got != words {
		t.Errorf("PanelWords of an envelope = %q, want %q", got, words)
	}
	for _, text := range []string{words, "", "<panel-message from=\"x\">unclosed"} {
		if got := PanelWords(text); got != text {
			t.Errorf("PanelWords(%q) = %q, want the text as it is", text, got)
		}
	}
}

func boolPtr(v bool) *bool { return &v }

func TestContinuationMessage(t *testing.T) {
	at := time.Date(2026, 5, 1, 14, 35, 0, 0, time.FixedZone("UTC+07", 7*3600))
	stamp := at.Local().Format("15:04 (UTC-07:00)")

	t.Run("reboot mid-turn with step and deduplicated work", func(t *testing.T) {
		msg := ContinuationMessage(Interruption{
			Cause:      InterruptReboot,
			At:         at,
			Busy:       true,
			ActiveStep: "  run tests ",
			Work:       []string{"build", " ", "build", "watcher"},
		})
		if !IsPanelMessage(msg) {
			t.Fatalf("expected panel-message envelope, got %q", msg)
		}
		for _, want := range []string{
			"<panel-message from=\"" + PanelRebootRecovery + "\">",
			"This session was interrupted mid-turn by a host shutdown at " + stamp + ".",
			"Active checklist step: run tests.",
			"Running in the background: build, watcher — those processes are gone and their results are lost.",
			"Check the state and continue from where you stopped.",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("message missing %q:\n%s", want, msg)
			}
		}
	})

	t.Run("reboot background-only without timestamp", func(t *testing.T) {
		msg := ContinuationMessage(Interruption{
			Cause: InterruptReboot,
			Work:  []string{"research-agent"},
		})
		if !strings.Contains(msg, "This session was interrupted by a host shutdown while background work was running.") {
			t.Errorf("unexpected background-only text:\n%s", msg)
		}
		if !strings.Contains(msg, "Running in the background: research-agent — those processes are gone and their results are lost.") {
			t.Errorf("missing background work:\n%s", msg)
		}
		if strings.Contains(msg, "Active checklist step:") {
			t.Errorf("unexpected step line:\n%s", msg)
		}
	})

	t.Run("planned shutdown saved", func(t *testing.T) {
		msg := ContinuationMessage(Interruption{
			Cause:         InterruptReboot,
			At:            at,
			Busy:          true,
			ShutdownSaved: boolPtr(true),
		})
		for _, want := range []string{
			"This session saved its state before the planned host shutdown at " + stamp + ".",
			"Check your saved notes and continue from where you stopped.",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("missing %q:\n%s", want, msg)
			}
		}
	})

	t.Run("planned shutdown unsaved mid-turn and idle", func(t *testing.T) {
		busyMsg := ContinuationMessage(Interruption{
			Cause:         InterruptReboot,
			At:            at,
			Busy:          true,
			ShutdownSaved: boolPtr(false),
		})
		if !strings.Contains(busyMsg, "The planned host shutdown interrupted this session mid-turn at "+stamp+" before it finished saving.") {
			t.Errorf("unexpected busy unsaved text:\n%s", busyMsg)
		}
		idleMsg := ContinuationMessage(Interruption{
			Cause:         InterruptReboot,
			At:            at,
			ShutdownSaved: boolPtr(false),
		})
		if !strings.Contains(idleMsg, "The planned host shutdown stopped this session at "+stamp+" before it finished saving.") {
			t.Errorf("unexpected idle unsaved text:\n%s", idleMsg)
		}
		if !strings.Contains(idleMsg, "Check the state and continue from where you stopped.") {
			t.Errorf("missing closing instruction:\n%s", idleMsg)
		}
	})

	t.Run("session restart mid-turn and background-only", func(t *testing.T) {
		msg := ContinuationMessage(Interruption{
			Cause:      InterruptRestart,
			At:         at,
			Busy:       true,
			ActiveStep: "deploy",
			Work:       []string{"dev-server"},
		})
		for _, want := range []string{
			"<panel-message from=\"" + PanelSessionRestart + "\">",
			"This session was interrupted mid-turn by a panel restart at " + stamp + ".",
			"Active checklist step: deploy.",
			"Running in the background: dev-server — those processes are gone and their results are lost.",
			"Check the state and continue from where you stopped.",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("restart message missing %q:\n%s", want, msg)
			}
		}

		bgMsg := ContinuationMessage(Interruption{
			Cause: InterruptRestart,
			Work:  []string{"watcher"},
		})
		if !strings.Contains(bgMsg, "This session was interrupted by a panel restart while background work was running.") {
			t.Errorf("unexpected background restart message:\n%s", bgMsg)
		}
	})
}
