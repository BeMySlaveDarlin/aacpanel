package check

import (
	"strings"
	"testing"
)

func TestQueuedAttachmentsStayVisibleUntilDelivery(t *testing.T) {
	parallel(t)
	for _, screen := range []struct{ name, size, pointer string }{
		{"phone", phoneScreen, phonePointer}, {"desk", deskScreen, deskPointer},
	} {
		t.Run(screen.name, func(t *testing.T) {
			type shown struct {
				Rows, Pictures int
				Files          []string
				Queued         bool
			}
			var got struct {
				Attachments []struct {
					Agent, Caption                    string
					Local, Waiting, Reload, Delivered shown
				}
			}
			runFixtureOn(t, "takeback.html", screen.size, screen.pointer, &got)
			if len(got.Attachments) != 4 {
				t.Fatalf("both agents with and without captions must run: %+v", got)
			}
			for _, row := range got.Attachments {
				for name, state := range map[string]shown{"local": row.Local, "waiting": row.Waiting, "reload": row.Reload, "delivered": row.Delivered} {
					files := len(state.Files) == 0
					if row.Caption != "" {
						files = len(state.Files) == 1 && state.Files[0] == "notes.txt"
					}
					if state.Rows != 1 || state.Pictures != 1 || !files || state.Queued != (name != "delivered") {
						t.Errorf("%s, caption %q, %s: attachment missing or message duplicated: %+v", row.Agent, row.Caption, name, state)
					}
				}
			}
		})
	}
}

// A row remains cancellable across the local/feed handoff and a reload, and
// the owner's queue settles its state without another transcript record.
func TestAQueuedMessageKeepsItsControlsUntilTheOwnerTakesIt(t *testing.T) {
	parallel(t)
	for _, screen := range []struct{ name, size, pointer string }{
		{"phone", phoneScreen, phonePointer}, {"desk", deskScreen, deskPointer},
	} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Results []struct {
					Agent                                                                  string `json:"agent"`
					Local, Transition, Reload, OwnerWins, Edit, Withdrawn, Race, Delivered bool
					Sent                                                                   []struct {
						Kind   string `json:"kind"`
						Params struct {
							MessageID string `json:"messageId"`
						} `json:"params"`
					} `json:"sent"`
				} `json:"results"`
				Ambiguous, Old, File, Repeated bool
			}
			runFixtureOn(t, "takeback.html", screen.size, screen.pointer, &got)
			if len(got.Results) != 2 {
				t.Fatalf("both agents must be exercised: %+v", got)
			}
			for _, r := range got.Results {
				for name, ok := range map[string]bool{"local": r.Local, "transition": r.Transition,
					"reload": r.Reload, "owner still waiting": r.OwnerWins, "edit": r.Edit, "withdrawn": r.Withdrawn, "delivery race": r.Race,
					"delivered": r.Delivered} {
					if !ok {
						t.Errorf("%s: %s lost the controls or left a stale queued row", r.Agent, name)
					}
				}
				if len(r.Sent) != 3 || r.Sent[1].Kind != "session.unqueue" || r.Sent[0].Params.MessageID == "" ||
					r.Sent[1].Params.MessageID != r.Sent[0].Params.MessageID || r.Sent[2].Params.MessageID != "delivered-input" {
					t.Errorf("%s: take back did not name the owner's message: %+v", r.Agent, r.Sent)
				}
			}
			if !got.Ambiguous || !got.Old || !got.File || !got.Repeated {
				t.Errorf("ambiguous or old input acquired a neighbour's ID, or files lost theirs: %+v", got)
			}
		})
	}
}

// holdRun is how the page dealt with messages written to a busy session (see
// the hold in takeback.html). It runs on the wide screen alone: the composer
// and the hold are one code on every screen, the wait is real time, and
// ArrowUp needs a keyboard.
type holdRun struct {
	Wait                                     int
	Waits                                    string
	Tools, EditedFiles, Sent, Unqueued       []string
	Closing                                  []string
	Open, Taken, Edited, Stays, RecalledGone bool
	UpRecalled, UpTyped, UpNothing, UpQueued bool
	UpRead                                   bool
	Recalled, Typed, FromQueue               string
	ReadFail, ReadField                      string
	Files, Nothing                           int
	FirstAfter, HiddenAfter, FreeAfter       int
}

func holdRunOf(t *testing.T) holdRun {
	t.Helper()
	var got struct{ Hold holdRun }
	runFixtureOn(t, "takeback.html", deskScreen, deskPointer, &got)
	if got.Hold.Wait <= 0 {
		t.Fatalf("the page did not run the hold: %+v", got.Hold)
	}
	return got.Hold
}

// A message to a busy session waits on the page for a moment before it
// leaves: the session's queue may hand it to the turn under way the moment
// it arrives, and only on the page is taking it back sure. The field stays
// open meanwhile, and messages leave in the order they were written.
func TestAMessageToABusySessionWaitsOnThePageFirst(t *testing.T) {
	h := holdRunOf(t)
	// A time of -1 is a message that never reached the host.
	if h.FirstAfter < h.Wait-100 {
		t.Errorf("the message reached the host %d ms after the press, before its %d ms on the page were up",
			h.FirstAfter, h.Wait)
	}
	if !h.Taken {
		t.Error("Take back on the page left the message in the feed")
	}
	if want := []string{"first in line", "second in line", "stays in line"}; strings.Join(h.Sent, "|") != strings.Join(want, "|") {
		t.Errorf("the host got %q, want %q: a message taken back, edited or brought back by ArrowUp "+
			"on the page went out anyway, one went twice, or the order broke", h.Sent, want)
	}
	if h.Files != 0 {
		t.Errorf("a message with a file edited back on the page still went out as %d file sends", h.Files)
	}
	if h.Waits != "queued · goes out in a moment" || strings.Join(h.Tools, "|") != "edit|take back" {
		t.Errorf("a message waiting on the page says %q with controls %q", h.Waits, h.Tools)
	}
	if !h.Open {
		t.Error("the field was shut while a message waited on the page")
	}
	if !h.Edited || len(h.EditedFiles) != 1 || h.EditedFiles[0] != "shot.png" {
		t.Errorf("Edit on the page: words back and the row gone %v, files back %q", h.Edited, h.EditedFiles)
	}
	if h.HiddenAfter < 0 || h.HiddenAfter >= h.Wait/2 {
		t.Errorf("a page put away sent the waiting message %d ms after the press instead of at once", h.HiddenAfter)
	}
	if h.FreeAfter < 0 || h.FreeAfter >= h.Wait/2 {
		t.Errorf("a message to a free session reached the host %d ms after the press instead of at once", h.FreeAfter)
	}
}

// A desktop tab closed while messages wait on the page: pagehide is the last
// the page runs, so every waiting message is started inside it, in the order
// written, and asked to outlive the page (keepalive). A body past the
// browser's bound for that goes as an ordinary request instead of failing.
func TestAPageClosedDuringTheHoldStartsEveryWaitingMessage(t *testing.T) {
	h := holdRunOf(t)
	want := []string{
		"session.file closing with a large file plain",
		"session.send closing one keepalive",
		"session.send closing two keepalive",
	}
	if strings.Join(h.Closing, "|") != strings.Join(want, "|") {
		t.Errorf("pagehide started %q before it returned, want %q: a message left waiting in a chain "+
			"or without keepalive is lost when the tab closes", h.Closing, want)
	}
}

// ArrowUp in an empty composer brings back the newest message on its way:
// from the page, or out of the session's queue as its Edit does, a refusal
// shown under the message. Words in the field keep the arrow for the caret.
func TestArrowUpBringsBackTheNewestMessageOnItsWay(t *testing.T) {
	h := holdRunOf(t)
	if !h.UpRecalled || h.Recalled != "recalled here" || !h.RecalledGone {
		t.Errorf("ArrowUp with a message waiting on the page: taken %v, field %q, row gone %v",
			h.UpRecalled, h.Recalled, h.RecalledGone)
	}
	if h.UpTyped || h.Typed != "half a thought" || !h.Stays {
		t.Errorf("ArrowUp with words in the field brought a message back: taken %v, field %q, row stays %v",
			h.UpTyped, h.Typed, h.Stays)
	}
	if h.UpNothing || h.Nothing != 0 {
		t.Errorf("ArrowUp with nothing on its way was taken (%v) or sent %d actions", h.UpNothing, h.Nothing)
	}
	if !h.UpQueued || h.FromQueue != "from the queue of the session" ||
		strings.Join(h.Unqueued, "|") != "session.unqueue server-input" {
		t.Errorf("ArrowUp with a message in the session's queue: taken %v, field %q, sent %q",
			h.UpQueued, h.FromQueue, h.Unqueued)
	}
	if !h.UpRead || !strings.Contains(h.ReadFail, "already delivered") || h.ReadField != "" {
		t.Errorf("ArrowUp on a message the session already read: taken %v, failure %q, field %q",
			h.UpRead, h.ReadFail, h.ReadField)
	}
}
