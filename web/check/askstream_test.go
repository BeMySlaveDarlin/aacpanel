package check

import (
	"reflect"
	"strings"
	"testing"
)

// A question with drawings asked by a session on the stream: the answer is
// structure there, so a free answer and the "discuss" item are open in a
// layout a terminal dialog closes them in, and a note beside the pick goes to
// the panel together with it.
func TestAStreamQuestionOpensWhatATerminalCannot(t *testing.T) {
	var got struct {
		Prose questionProseSeen `json:"prose"`
		Own   bool              `json:"own"`
		Drop  bool              `json:"drop"`
		Swap  []bool            `json:"swap"`
		Note  bool              `json:"note"`
		Sent  []struct {
			Kind   string         `json:"kind"`
			Params map[string]any `json:"params"`
		} `json:"sent"`
		WaitingStale bool `json:"waitingStale"`
		Idle         *struct {
			HasForm     bool   `json:"hasForm"`
			HasStale    bool   `json:"hasStale"`
			Controls    int    `json:"controls"`
			Text        string `json:"text"`
			HeadWord    string `json:"headWord"`
			MovePill    bool   `json:"movePill"`
			Placeholder string `json:"placeholder"`
			LagForm     bool   `json:"lagForm"`
			LagStale    bool   `json:"lagStale"`
			Sent        []struct {
				Kind   string         `json:"kind"`
				Params map[string]any `json:"params"`
			} `json:"sent"`
		} `json:"idle"`
	}
	runFixture(t, "askstream.html", &got)
	if got.Idle == nil {
		t.Fatal("missing idle state checks before waiting state")
	}
	if got.Idle.HasForm {
		t.Error("an idle session opened an interactive question form")
	}
	if !got.Idle.HasStale {
		t.Error("an idle session did not show the unanswered question read-only")
	}
	if got.Idle.Controls != 0 {
		t.Errorf("read-only stale question has %d interactive controls", got.Idle.Controls)
	}
	lower := strings.ToLower(got.Idle.Text)
	if !strings.Contains(lower, "restarted") || !strings.Contains(lower, "ordinary message") || !strings.Contains(got.Idle.Text, "Keep the side menu") {
		t.Errorf("stale question card missed text or restart note: %q", got.Idle.Text)
	}
	if got.Idle.HeadWord != "idle" {
		t.Errorf("idle session head word = %q, want idle", got.Idle.HeadWord)
	}
	if got.Idle.MovePill {
		t.Error("idle session still drew a move pill for a stale question")
	}
	if got.Idle.Placeholder == "your words dismiss the question" {
		t.Error("composer still claimed words dismiss the stale question")
	}
	if len(got.Idle.Sent) != 1 || got.Idle.Sent[0].Kind != "session.send" || got.Idle.Sent[0].Params["text"] != "Continue with option 1." {
		t.Errorf("composer on stale question sent %+v, want single session.send", got.Idle.Sent)
	}
	if !got.Idle.LagForm || got.Idle.LagStale {
		t.Errorf("a question asked after the process started was not its form while the snapshot lagged: form %v, read-only %v", got.Idle.LagForm, got.Idle.LagStale)
	}
	if got.WaitingStale {
		t.Error("waiting session still rendered the read-only stale question card")
	}
	checkQuestionProse(t, got.Prose)

	if !got.Own {
		t.Error("the free answer is shut for a stream session: the limit of a terminal dialog was carried over")
	}
	if !got.Drop {
		t.Error("the question of a stream session lost a way to be dismissed: the form's own button is missing or shut, or the field under it no longer dismisses it")
	}
	if !reflect.DeepEqual(got.Swap, []bool{false, false}) {
		t.Errorf("a single choice kept the pick under words of one's own, or the words under a pick: %v", got.Swap)
	}
	if !got.Note {
		t.Fatal("no field for a note appeared beside the pick")
	}
	if len(got.Sent) != 1 || got.Sent[0].Kind != "session.answer" {
		t.Fatalf("the panel was asked %+v", got.Sent)
	}
	notes, _ := got.Sent[0].Params["notes"].([]any)
	if len(notes) != 1 || notes[0] != "but keep the search in it" {
		t.Errorf("the note did not go with the answer: %+v", got.Sent[0].Params)
	}
	if _, words := got.Sent[0].Params["texts"]; words {
		t.Errorf("words of one's own went with the pick of a single choice: %+v", got.Sent[0].Params)
	}
}

// fastCard is what a question card sent when it was answered faster than it
// was drawn, and how many times it said it was answered.
type fastCard struct {
	Sent []struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"sent"`
	Answered int `json:"answered"`
}

// answer checks that a card sent one answer, and that it is want.
func (c fastCard) answer(t *testing.T, what string, want map[string]any) {
	t.Helper()
	if len(c.Sent) != 1 || c.Answered != 1 {
		t.Errorf("%s: the panel was asked %d times and the card answered %d: %+v", what, len(c.Sent), c.Answered, c.Sent)
		return
	}
	if c.Sent[0].Kind != "session.answer" || c.Sent[0].Target != "acme" {
		t.Errorf("%s: the panel was asked %+v", what, c.Sent[0])
	}
	if !reflect.DeepEqual(c.Sent[0].Params, want) {
		t.Errorf("%s: the answer went as %v, want %v", what, c.Sent[0].Params, want)
	}
}

// Inputs that come faster than a question card is drawn all reach the answer,
// and the card sends it once. Two options of a multiple choice tapped in one
// go stay picked, and a third tap, a note and Send in one go send the three
// picks with the note; Send tapped twice in one go sends one answer. Words of
// one's own opened beside a pick keep it, stay open through a further pick and
// go with both picks. A form of an MCP server keeps two picks of one field, a
// switch flipped twice and words typed in the same go as Send, and sends them
// once. An input built on the values of the last drawing drops the one before
// it, and a Send that reads whether an answer is going from the last drawing
// sends a second.
func TestInputsFasterThanTheCardAllReachTheAnswer(t *testing.T) {
	var got struct {
		First  []int    `json:"first"`
		Round  fastCard `json:"round"`
		Twice  fastCard `json:"twice"`
		Beside struct {
			Picked []int `json:"picked"`
			Open   bool  `json:"open"`
		} `json:"beside"`
		Own  fastCard `json:"own"`
		Form fastCard `json:"form"`
	}
	runFixture(t, "askfast.html", &got)

	if !reflect.DeepEqual(got.First, []int{1, 3}) {
		t.Errorf("after two taps in one go the card holds %v picked, not 1 and 3", got.First)
	}
	got.Round.answer(t, "the round", map[string]any{
		"ask":   "toolu_ask_fast",
		"picks": []any{[]any{1.0, 3.0, 2.0}},
		"notes": []any{"and the shell scripts"},
	})
	got.Twice.answer(t, "Send twice", map[string]any{
		"ask":   "toolu_ask_twice",
		"picks": []any{[]any{1.0}},
	})
	if !reflect.DeepEqual(got.Beside.Picked, []int{1, 3}) || !got.Beside.Open {
		t.Errorf("words of one's own beside a multiple choice left %v picked, the field open: %v",
			got.Beside.Picked, got.Beside.Open)
	}
	got.Own.answer(t, "own words beside the picks", map[string]any{
		"ask":   "toolu_ask_own",
		"picks": []any{[]any{1.0, 3.0}},
		"texts": []any{"a smoke run"},
	})
	got.Form.answer(t, "the form", map[string]any{
		"ask":   "elicit-fast",
		"picks": []any{[]any{1.0, 3.0}, []any{}, []any{2.0}},
		"texts": []any{"", "it fails one run in ten", ""},
	})
}

// A round goes on past a question with no answer: the way on says Skip while a
// step has none, a field of spaces included, the summary marks the question and
// the answer carries nothing for it. A round passed whole is dismissed rather
// than sent, and a Gemini dialog in a terminal, where the host cannot skip,
// offers no skip and says what it waits for.
func TestARoundGoesOnPastAQuestionWithNoAnswer(t *testing.T) {
	var got struct {
		Skip struct {
			Blank    string   `json:"blank"`
			Spaces   string   `json:"spaces"`
			Answered string   `json:"answered"`
			Summary  []string `json:"summary"`
			Round    fastCard `json:"round"`
		} `json:"skip"`
		Blank struct {
			Off     bool `json:"off"`
			Dismiss bool `json:"dismiss"`
		} `json:"blank"`
		Whole struct {
			Step string `json:"step"`
			Off  bool   `json:"off"`
			Why  string `json:"why"`
		} `json:"whole"`
	}
	runFixture(t, "askfast.html", &got)

	s := got.Skip
	if s.Blank != "Skip ›" || s.Spaces != "Skip ›" || s.Answered != "›" {
		t.Errorf("the way on reads %q with no answer, %q with spaces for one and %q with an answer", s.Blank, s.Spaces, s.Answered)
	}
	if !reflect.DeepEqual(s.Summary, []string{"B", "Skipped", "Today"}) {
		t.Errorf("the summary of a round with its second question skipped reads %q", s.Summary)
	}
	s.Round.answer(t, "a round with a question skipped", map[string]any{
		"ask":   "toolu_ask_skip",
		"picks": []any{[]any{2.0}, []any{}, []any{1.0}},
	})
	if !got.Blank.Off || !got.Blank.Dismiss {
		t.Errorf("a round passed whole leaves %+v: nothing to send, and only Dismiss open", got.Blank)
	}
	if w := got.Whole; w.Step != "›" || !w.Off || !strings.Contains(w.Why, "cannot skip one question") {
		t.Errorf("a round the host cannot skip in leaves %+v", w)
	}
}

// What the card draws of a question beside the answer. A single question
// stands under its header; the option the session recommends in words carries
// the brief's mark over a label without the words, and a pick of it is the
// answer, with no Send to press; an arrow only goes from option to option. The strip over a round goes to the step
// tapped, forward and back, and sends nothing. An answer on its way puts the
// card down to a bar that says so and is not a card of the feed; the host
// refusing it brings the card back with the reason, and nothing is marked
// answered.
func TestTheCardOfAQuestionIsTheCardOfABrief(t *testing.T) {
	var got struct {
		Single struct {
			Where  string   `json:"where"`
			Marks  []bool   `json:"marks"`
			Labels []string `json:"labels"`
			Send   bool     `json:"send"`
		} `json:"single"`
		Arrow struct {
			Taken  bool `json:"taken"`
			Moved  bool `json:"moved"`
			Picked int  `json:"picked"`
			Sent   int  `json:"sent"`
		} `json:"arrow"`
		Tap    fastCard `json:"tap"`
		Secret struct {
			Type string `json:"type"`
			Seen bool   `json:"seen"`
		} `json:"secret"`
		Deaf struct {
			Off bool   `json:"off"`
			Dim bool   `json:"dim"`
			Why string `json:"why"`
		} `json:"deaf"`
		Strip []struct {
			Where    string `json:"where"`
			Question string `json:"question"`
			Current  int    `json:"current"`
		} `json:"strip"`
		StripSent int `json:"stripSent"`
		Going     struct {
			Text  string `json:"text"`
			Going bool   `json:"going"`
			Card  bool   `json:"card"`
			Form  bool   `json:"form"`
		} `json:"going"`
		Refused struct {
			Error    string `json:"error"`
			Options  int    `json:"options"`
			Answered int    `json:"answered"`
			Sent     int    `json:"sent"`
			Bar      bool   `json:"bar"`
		} `json:"refused"`
	}
	runFixture(t, "askfast.html", &got)

	s := got.Single
	if s.Where != "Menu" {
		t.Errorf("a single question stands under %q, not under its header", s.Where)
	}
	if !reflect.DeepEqual(s.Marks, []bool{false, true}) || !reflect.DeepEqual(s.Labels, []string{"Keep the side menu", "Move it to the top bar"}) {
		t.Errorf("the recommendation in words reads as marks %v over labels %q: the mark goes over the recommended option, and the words leave its label",
			s.Marks, s.Labels)
	}
	if s.Send {
		t.Error("a single question stands with Send under it: a tap on an option is the answer")
	}
	if a := got.Arrow; !a.Taken || !a.Moved || a.Picked != 0 || a.Sent != 0 {
		t.Errorf("an arrow among the options leaves %+v: it moves the focus and picks nothing, since a pick is the answer", a)
	}
	got.Tap.answer(t, "Enter on an option", map[string]any{"ask": "toolu_ask_menu", "picks": []any{[]any{2.0}}})

	if got.Secret.Type != "password" || !got.Secret.Seen {
		t.Errorf("the field for secret words of one's own reads %+v: it hides what is typed, not itself", got.Secret)
	}

	if d := got.Deaf; !d.Off || !d.Dim || d.Why == "" {
		t.Errorf("a host that takes no answers leaves the options %+v: they are off, look it, and the card says why", d)
	}

	want := []struct{ where, question string }{
		{"Question 3 of 3 · When", "When does it ship?"},
		{"Question 2 of 3 · Region", "Choose the region"},
	}
	if len(got.Strip) != len(want) {
		t.Fatalf("the strip went %d steps: %+v", len(got.Strip), got.Strip)
	}
	for i, w := range want {
		g := got.Strip[i]
		if g.Where != w.where || g.Question != w.question || g.Current != 2-i {
			t.Errorf("a tap on step %d of the strip shows %+v, want %q under %q", 3-i, g, w.question, w.where)
		}
	}
	if got.StripSent != 0 {
		t.Errorf("going along the strip sent %d requests", got.StripSent)
	}

	g := got.Going
	if g.Text != "Sending the answer…" || !g.Going || g.Card || g.Form {
		t.Errorf("an answer on its way reads %+v: a bar of its own in place of the card, not a card of the feed (.sent)", g)
	}
	r := got.Refused
	if r.Error != "tmux: no session acme on the host" || r.Options != 2 || r.Bar || r.Sent != 1 || r.Answered != 0 {
		t.Errorf("a refused answer leaves %+v: the card comes back with the host's reason and is not marked answered", r)
	}
}
