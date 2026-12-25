package check

import (
	"slices"
	"strings"
	"testing"
)

type cancelSent struct {
	Kind, Target string
	Params       map[string]any
}

type cancelRound struct {
	Asked struct {
		Slot int
		Word string
	}
	Cancel struct {
		Slot  int
		Label string
		Off   bool
		Plate string
		Gone  bool
	}
	Sheet bool
	Sent  []cancelSent
	Toast string
	Word  string
	Back  struct {
		Slot int
		Off  bool
	}
}

type cancelPage struct {
	Restart, Close cancelRound
	Asleep         struct {
		Ring  []string
		Plate string
	}
	Tools map[string]map[string][]string
	Desk  map[string]map[string]struct {
		Left, Right   []string
		Convert, Note string
	}
	Notes             struct{ Saving, Asks, Idle, Forced string }
	RowSent, DeskSent []cancelSent
	Old               struct {
		Disabled bool
		Note     string
	}
	Quick struct {
		Label   string
		Restart bool
	}
}

func cancelPrepare(t *testing.T) cancelPage {
	t.Helper()
	var got cancelPage
	runFixture(t, "cancelprepare.html", &got)
	return got
}

// The button that asked for a preparation turns into its cancel in the same
// place as soon as the row shows it, and back once it is off: no wait of the
// press stands in between either way.
func TestThePieCancelsAPreparationWhereItWasAsked(t *testing.T) {
	got := cancelPrepare(t)
	for _, c := range []struct {
		name  string
		round cancelRound
		word  string
	}{
		{"restart", got.Restart, "restart queued · after the turn"},
		{"close", got.Close, "close queued · after the turn"},
	} {
		r := c.round
		if r.Asked.Word != c.word {
			t.Errorf("%s: the card reads %q, expected %q", c.name, r.Asked.Word, c.word)
		}
		if r.Cancel.Label != "Cancel the "+c.name || r.Cancel.Slot != r.Asked.Slot || r.Cancel.Off || !r.Cancel.Gone {
			t.Errorf("%s: the cancel stands as %+v, the button stood in slot %d", c.name, r.Cancel, r.Asked.Slot)
		}
		if r.Cancel.Plate != "Cancel the "+c.name+" · waiting 12m for its turn to end" {
			t.Errorf("%s: the plate says %q", c.name, r.Cancel.Plate)
		}
		if r.Sheet || len(r.Sent) != 1 || r.Sent[0].Kind != "session.prepare.cancel" || r.Sent[0].Target != "lab" ||
			len(r.Sent[0].Params) != 1 || r.Sent[0].Params["conversation"] != "c-lab" {
			t.Errorf("%s: the press asked again (%v) or sent %+v", c.name, r.Sheet, r.Sent)
		}
		if !strings.Contains(r.Toast, "Preparation of lab cancelled") || !strings.Contains(r.Toast, "before the session was asked to prepare") {
			t.Errorf("%s: the answer of the host is not said: %q", c.name, r.Toast)
		}
		if r.Word != "working" || r.Back.Off || r.Back.Slot != r.Asked.Slot {
			t.Errorf("%s: after the cancel the card reads %q, its button is %+v", c.name, r.Word, r.Back)
		}
	}
	if !slices.Contains(got.Asleep.Ring, "cancel") || slices.Contains(got.Asleep.Ring, "convert") ||
		got.Asleep.Plate != "Cancel the restart · waiting 2h for its pause to end" {
		t.Errorf("a sleeping session: %+v", got.Asleep)
	}
	if got.Quick.Label != "Cancel the wrap-up" || got.Quick.Restart {
		t.Errorf("the ring of quick commands: %+v", got.Quick)
	}
}

// Each preparation is called off in place of the line that asks for it; one
// the list has no line of its own for stands in place of the restart, and of
// the close where a list has no restart.
func TestTheToolsOfEveryAgentCancelInPlace(t *testing.T) {
	got := cancelPrepare(t)
	plain := map[string][]string{
		"claude": {"Reset context", "Convert session", "Close the session"},
		"home":   {"Reset context", "Convert session", "Restart the session"},
		"codex":  {"Stop the turn", "Reset context", "Restart the session", "Convert session", "Close the session"},
		"agy":    {"Stop the turn", "Reset context", "Restart the session", "Convert session", "Close the session"},
	}
	names := map[string]string{"restart": "restart", "reset": "reset", "convert": "conversion", "close": "close", "finalize": "wrap-up"}
	own := map[string]string{"restart": "Restart the session", "reset": "Reset context", "convert": "Convert session", "close": "Close the session"}
	in := func(list []string, finish string) []string {
		out := slices.Clone(list)
		for _, line := range []string{own[finish], "Restart the session", "Close the session"} {
			if i := slices.Index(out, line); i >= 0 {
				out[i] = "Cancel the " + names[finish]
				return out
			}
		}
		return out
	}
	for agent, list := range plain {
		for finish := range names {
			if lines, want := got.Tools[agent][finish], in(list, finish); !slices.Equal(lines, want) {
				t.Errorf("%s, %s: the tools list %v, expected %v", agent, finish, lines, want)
			}
			left, right := []string{"Restart the session", "Stop the turn"}, []string{"Reset context", "Close the session"}
			if agent == "home" {
				right = right[:1]
			}
			convert := "convert"
			switch {
			case finish == "convert":
				convert = "Cancel the conversion"
			case slices.Contains(right, own[finish]):
				right = in(right, finish)
			default:
				left = in(left, finish)
			}
			desk := got.Desk[agent][finish]
			if want := names[finish] + " · waiting 3m for it to save its work"; desk.Note != want {
				t.Errorf("%s, %s: the panel of the desk says %q, expected %q", agent, finish, desk.Note, want)
			}
			if !slices.Equal(desk.Left, left) || !slices.Equal(desk.Right, right) || desk.Convert != convert {
				t.Errorf("%s, %s: the panel of the desk has %+v, expected %v, %v and %q", agent, finish, desk, left, right, convert)
			}
		}
	}
	for name, sent := range map[string][]cancelSent{"tools": got.RowSent, "desk": got.DeskSent} {
		if len(sent) != 1 || sent[0].Kind != "session.prepare.cancel" || sent[0].Target != "codex-1a2b3c4d" || sent[0].Params["conversation"] != "c-codex" {
			t.Errorf("%s: the cancel sent %+v", name, sent)
		}
	}
	if !got.Old.Disabled || !strings.Contains(got.Old.Note, "does not know the action “session.prepare.cancel”") {
		t.Errorf("a service without the action: %+v", got.Old)
	}
}

func TestTheCancelSaysHowLongAndWhatFor(t *testing.T) {
	notes := cancelPrepare(t).Notes
	for name, c := range map[string][2]string{
		"a session that saves":        {notes.Saving, "waiting 3m for it to save its work"},
		"a question on the way":       {notes.Asks, "waiting 3m for your answer"},
		"a session about to be asked": {notes.Idle, "waiting 3m for it to take the request"},
		"a reminded session":          {notes.Forced, "waiting 8m for it to save its work · goes ahead anyway in 2m"},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: the note says %q, expected %q", name, c[0], c[1])
		}
	}
}

// A preparation is on its row from the moment the service has it, over the
// snapshot already read: that ends the wait of the press, and its going ends
// the wait of the cancel. One that left no phase ends with the next snapshot.
func TestPreparationWaitsEndWithThePhaseOfTheRow(t *testing.T) {
	task := func(kind string, more map[string]any) map[string]any {
		out := map[string]any{"kind": kind, "target": "lab", "before": []string{"lab"}, "seen": 1000, "was": "c-lab||stream",
			"params": map[string]any{"prepare": kind != "cancel"}, "flying": false}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	row := func(phase string) []any {
		s := map[string]any{"session": "lab", "sessionId": "c-lab"}
		if phase != "" {
			s["restartPhase"] = map[string]any{"phase": phase}
		}
		return []any{s}
	}
	immediate := map[string]any{"params": map[string]any{"prepare": false}}
	flying := map[string]any{"flying": true}
	cases := []struct {
		name string
		task map[string]any
		at   int
		rows []any
		want bool
	}{
		{"the phase is on the row, the host not read again", task("restart", nil), 1000, row("queued"), true},
		{"the phase of a close", task("close", nil), 1000, row("queued"), true},
		{"answered, no phase in the snapshot in hand", task("restart", nil), 1000, row(""), false},
		{"answered, no phase in the next one: over or cancelled elsewhere", task("restart", nil), 1001, row(""), true},
		{"not answered yet", task("restart", flying), 1001, row(""), false},
		{"a close with no saving stays until the session goes", task("close", immediate), 1001, row("saving"), false},
		{"the cancel is on its way", task("cancel", nil), 1001, row("queued"), false},
		{"the cancelled phase is gone", task("cancel", nil), 1000, row(""), true},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		names := []string{}
		if len(c.rows) > 0 {
			names = append(names, "lab")
		}
		calls[i] = []any{c.task, names, c.at, map[string]any{"lab": "c-lab||stream"}, map[string]any{}, c.rows}
	}
	for i, done := range runModuleJS(t, "src/catchup.js", "settled", calls) {
		if done != cases[i].want {
			t.Errorf("%s: settled=%v, expected %v", cases[i].name, done, cases[i].want)
		}
	}
}
