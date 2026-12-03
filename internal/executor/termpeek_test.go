package executor

import (
	"encoding/json"
	"testing"

	"aacpanel/internal/action"
)

// The tail of a step is what its command printed: not the empty rows of the
// screen under it, nor the line tmux keeps about the exit of a finished pane.
func TestAStepCaptureIsWhatTheCommandPrinted(t *testing.T) {
	screen := "chain-ok\n/opt/proj\n\n\n\n\nPane is dead (status 0, Thu Nov 19 00:10:44 2026)\n\n"
	if got := printed(screen, true); got != "chain-ok\n/opt/proj" {
		t.Errorf("a finished step reads %q", got)
	}
	if got := printed("waiting for the key…\n\n\n", false); got != "waiting for the key…" {
		t.Errorf("a running step reads %q", got)
	}
	// While the command runs, a line of its own is never taken for the pane's.
	if got := printed("Pane is dead (status 1, …)\n", false); got != "Pane is dead (status 1, …)" {
		t.Errorf("a live pane lost a printed line: %q", got)
	}
}

// A step's command ends three ways in tmux's eyes: with a status, by a
// signal with no status, or closed and not yet reaped, with neither. Only the
// first two are an end; the third is read again on the next peek, and a
// signal is the shell's code for it.
func TestAStepPeekTellsHowItsCommandEnded(t *testing.T) {
	prev := panelTmux
	panelTmux = "panel"
	t.Cleanup(func() { panelTmux = prev })
	stub := newTmuxStub(t, nil, "out\n")
	for _, c := range []struct {
		state string
		want  action.TermPeekResult
	}{
		{"0::", action.TermPeekResult{}},
		{"0:3:", action.TermPeekResult{}},
		{"1:3:", action.TermPeekResult{Dead: true, Status: 3}},
		{"1:0:", action.TermPeekResult{Dead: true}},
		{"1::9", action.TermPeekResult{Dead: true, Status: 137}},
		{"1::", action.TermPeekResult{}},
		{"1::0", action.TermPeekResult{}},
	} {
		stub.reply("display-message", c.state+"\n")
		raw, err := (&Executor{}).termPeek(t.Context(), "t-0123abcd", "", nil)
		if err != nil {
			t.Errorf("%q: %v", c.state, err)
			continue
		}
		var got action.TermPeekResult
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if got.Dead != c.want.Dead || got.Status != c.want.Status {
			t.Errorf("%q reads dead %v status %d, want dead %v status %d", c.state, got.Dead, got.Status, c.want.Dead, c.want.Status)
		}
	}
	for _, state := range []string{"", "1", "2::", "1:x:", "1::x", "1 0"} {
		stub.reply("display-message", state+"\n")
		if _, err := (&Executor{}).termPeek(t.Context(), "t-0123abcd", "", nil); err == nil {
			t.Errorf("%q read as a state", state)
		}
	}
}
