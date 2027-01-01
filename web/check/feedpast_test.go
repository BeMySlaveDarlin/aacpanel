package check

import (
	"reflect"
	"slices"
	"testing"
)

const (
	pastNow = "0b6c1a2e-3d4f-4a5b-8c6d-000000000001"
	pastMid = "0b6c1a2e-3d4f-4a5b-8c6d-000000000002"
	pastOld = "0b6c1a2e-3d4f-4a5b-8c6d-000000000003"
)

// The feed goes on above the start of the conversation with the ones the
// session ran before it. They hold the same positions, so what is opened from
// one, and where the reader stood in it, is told by the conversation.
func TestFeedGoesOnAcrossARestart(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name, size, pointer string
	}{
		{"phone", phoneScreen, phonePointer},
		{"desktop", deskScreen, deskPointer},
	} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Opened  struct{ Reads, Asked []string }
				Moved   []int
				Reads   []string
				Asked   []string
				Order   []string
				Opens   []string
				Walk    []string
				Swapped []string
				Young   []string
				Back    string
				Around  struct {
					Away bool
					Runs []string
				}
				Tail struct {
					More bool
					Runs []string
				}
				Again struct {
					Runs  []string
					Reads int
				}
				Fresh struct {
					Lines                 []string
					Word                  string
					Failed, Under, InView bool
					Moved, Held           int
				}
				Refused map[string]struct {
					Rows, Runs   int
					Failed, More bool
				}
				Places, Redrawn, Buttons, SwappedAsked int
				Stamped, Ended, Closed                 bool
				Error                                  string
			}
			runFixtureOn(t, "feedpast.html", screen.size, screen.pointer, &got)
			if got.Error != "" {
				t.Fatal(got.Error)
			}
			if want := []string{pastNow}; !reflect.DeepEqual(got.Opened.Reads, want) || !reflect.DeepEqual(got.Opened.Asked, want) {
				t.Errorf("a conversation open at its end read %v and asked %v, want its own rows and one question of what was before",
					got.Opened.Reads, got.Opened.Asked)
			}
			if want := []string{pastNow, pastMid, pastMid + " before 10", pastOld}; !reflect.DeepEqual(got.Reads, want) {
				t.Errorf("the way up read %v, want %v", got.Reads, want)
			}
			if want := []string{pastNow, pastMid, pastOld}; !reflect.DeepEqual(got.Asked, want) {
				t.Errorf("the way up asked what was before %v, want %v once each", got.Asked, want)
			}
			for n, moved := range got.Moved {
				if moved > 1 {
					t.Errorf("piece %d moved the row under the eyes by %d px", n+1, moved)
				}
			}
			if want := []string{
				"old question 10", "old answer 11", "old answer 31", "agent switched",
				"mid answer 1", "mid answer 2", "mid question 10", "mid answer 11", "mid answer 31", "session restarted",
				"now question 10", "now answer 11", "now answer 31",
			}; !reflect.DeepEqual(got.Order, want) {
				t.Errorf("the feed reads %v, want %v", got.Order, want)
			}
			if !got.Stamped || !got.Ended {
				t.Errorf("every switch says when: %v; the first conversation ends the way up: %v", got.Stamped, got.Ended)
			}
			if got.Places != 1 {
				t.Errorf("position 11 names %d rows, want the one of the conversation on screen", got.Places)
			}
			if got.Redrawn != 0 {
				t.Errorf("a new line in the conversation drew the ones above it %d times", got.Redrawn)
			}
			if got.Buttons != 0 || !got.Closed {
				t.Errorf("an earlier conversation has %d buttons to act with, want none; its closed request says how it ended: %v", got.Buttons, got.Closed)
			}
			want := []string{
				"act moved",
				"call " + pastMid + " 30", "call " + pastNow + " 30",
				"file " + pastMid + " /srv/out/mid.md", "file " + pastMid + " docs/plan.md", "file " + pastNow + " /srv/out/now.md",
				"call " + pastMid + " 30",
				"agent " + pastMid + ":a1b2c3",
			}
			if screen.name == "desktop" {
				want = slices.Insert(want, 6, "file "+pastMid+" docs/plan.md")
			}
			if !reflect.DeepEqual(got.Opens, want) {
				t.Errorf("what was opened is asked of\n%q\nwant\n%q", got.Opens, want)
			}
			if got.Back != "now question 10" {
				t.Errorf("left inside an earlier conversation, the feed came back at %q, want the start of the present one", got.Back)
			}
			if want := []string{"long question 21", "mid question 10", "old question 10"}; !reflect.DeepEqual(got.Walk, want) {
				t.Errorf("the walk over the person's messages went %v, want %v", got.Walk, want)
			}
			if w := got.Around; !w.Away || !slices.Contains(w.Runs, "earlier conversation") {
				t.Errorf("a window read to the start of the conversation: %+v, want what was before it above", w)
			}
			if !got.Tail.More || len(got.Tail.Runs) != 0 {
				t.Errorf("back at the end, with the start not read: %+v, want nothing of the past on screen", got.Tail)
			}
			if !slices.Contains(got.Again.Runs, "earlier conversation") || got.Again.Reads != 1 {
				t.Errorf("read up to the start again: %+v, want the past that was read already", got.Again)
			}
			if want := []string{"denied question 10", "denied answer 11", "denied answer 31"}; !reflect.DeepEqual(got.Swapped, want) || got.SwappedAsked != 1 {
				t.Errorf("another conversation took the screen and reads %v, asked what was before it %d times, want its own rows alone and one question",
					got.Swapped, got.SwappedAsked)
			}
			if f := got.Fresh; !reflect.DeepEqual(f.Lines, []string{"context cleared"}) || f.Failed || !f.Under || !f.InView ||
				f.Word != "The conversation has not started yet — the feed appears with the first message" {
				t.Errorf("a session with nothing said yet: %+v, want what was before it, and the word under the switch", f)
			}
			if !reflect.DeepEqual(got.Young, []string{"session restarted"}) {
				t.Errorf("a restart written down after its conversation was on screen left %q above it", got.Young)
			}
			if got.Fresh.Moved > 1 || got.Fresh.Held > 1 {
				t.Errorf("in a session with nothing said yet the row under the eyes moved by %d px as a piece was read above it, and by %d as the feed grew below",
					got.Fresh.Moved, got.Fresh.Held)
			}
			for _, name := range []string{"previous", "feed"} {
				if r := got.Refused[name]; r.Rows == 0 || r.Runs != 0 || r.Failed || r.More {
					t.Errorf("a refusal of %s: %+v, want the feed as it was read and nothing said of it", name, r)
				}
			}
		})
	}
}
