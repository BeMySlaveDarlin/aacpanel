package check

import (
	"strings"
	"testing"
)

// talkOff is how the header reads a session with the link gone.
type talkOff struct {
	Word    string `json:"word"`
	Dot     string `json:"dot"`
	Pct     string `json:"pct"`
	Desk    string `json:"desk"`
	DeskDot string `json:"deskDot"`
}

// The header of a conversation on a phone holds the way back, the name with
// how the session stands under it, and one button the tools of the session
// live behind. A long name keeps its tail apart from its middle rather than
// running; the tools open in a sheet a line each, with words, and a pick of
// what to watch puts the sheet down.
func TestThePhoneHeaderKeepsTheToolsBehindOneButton(t *testing.T) {
	var got struct {
		Files        bool     `json:"files"`
		Close        bool     `json:"close"`
		Back         bool     `json:"back"`
		More         bool     `json:"more"`
		Buttons      int      `json:"buttons"`
		OldTools     int      `json:"oldTools"`
		Running      int      `json:"running"`
		Dot          string   `json:"dot"`
		BusyWord     string   `json:"busyWord"`
		Offline      talkOff  `json:"offline"`
		Word         string   `json:"word"`
		Label        string   `json:"label"`
		Tail         string   `json:"tail"`
		Lines        []string `json:"lines"`
		Title        string   `json:"title"`
		Where        string   `json:"where"`
		Segs         []string `json:"segs"`
		ClosedOnPick bool     `json:"closedOnPick"`
		FeedGone     bool     `json:"feedGone"`
		MoreStays    bool     `json:"moreStays"`
	}
	runFixture(t, "talkhead.html", &got)

	if !got.More || !got.Close || got.Back {
		t.Fatalf("the header has no close button, still shows a back chevron, or misses the tools button: %+v", got)
	}
	if got.OldTools != 0 || got.Buttons != 3 {
		t.Errorf("the header carries %d old tools among %d buttons — expected Files, More and Close",
			got.OldTools, got.Buttons)
	}
	if got.Running != 0 {
		t.Error("the name runs as a marquee again: a line in motion at the top of the screen pulls the eye all night")
	}
	// The head says the state in the words of the session's card.
	if got.BusyWord != "working" {
		t.Errorf("a session at work says %q", got.BusyWord)
	}
	// Without a link the state is a snapshot's: dated, not said as now. The
	// chip of the app bar already says the link is gone; the line does not
	// repeat it, it says what the state is true as of.
	if off := got.Offline; off.Word != "as of 22:41" || off.Dot != "off" || !strings.HasPrefix(off.Pct, "12.4") {
		t.Errorf("a session seen without a link reads %q with its dot %q and context %q — meant 12.4%% · as of 22:41, hollow",
			off.Word, off.Dot, off.Pct)
	}
	if off := got.Offline; off.Desk != "as of 22:41" || !strings.Contains(off.DeskDot, "dkoff") {
		t.Errorf("the wide header without a link reads %q with its dot %q", off.Desk, off.DeskDot)
	}
	// The dialog keeps its waiting tone while the head names the person's move.
	if got.Dot != "waiting" || got.Word != "your move" {
		t.Errorf("a session waiting on a question stands as %q, saying %q", got.Dot, got.Word)
	}
	if got.Label != "acme-fingerprint-rotation-review-2" {
		t.Errorf("the name reads %q to a screen reader — it is meant whole", got.Label)
	}
	if got.Tail != "-review-2" {
		t.Errorf("a long name does not keep its tail apart: tail %q", got.Tail)
	}

	want := []string{"Watch with", "Window on", "Remote Control"}
	joined := strings.Join(got.Lines, " | ")
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Errorf("the tools sheet has no line %q: %s", w, joined)
		}
	}
	if strings.Contains(joined, "Files of the project") {
		t.Errorf("Files still lives in the tools sheet: %s", joined)
	}
	if !got.Files {
		t.Error("Files has no button beside the tools")
	}
	if got.Title != "acme-fingerprint-rotation-review-2" || got.Where != "/srv/proj/panel" {
		t.Errorf("the sheet opens on %q at %q — the name whole and where the session works", got.Title, got.Where)
	}
	if strings.Join(got.Segs, " ") != "Feed:true Terminal:false" {
		t.Errorf("what to watch with reads %v — worded, the feed picked on a phone", got.Segs)
	}
	if !got.ClosedOnPick || !got.FeedGone || !got.MoreStays {
		t.Errorf("picking the terminal: sheet put down %v, the feed gave way %v, the tools still at hand %v",
			got.ClosedOnPick, got.FeedGone, got.MoreStays)
	}
}
