package check

import (
	"strings"
	"testing"
)

type keptNote struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	EndLine int    `json:"endLine"`
	Quote   string `json:"quote"`
	Text    string `json:"text"`
}

type repoNotesShot struct {
	MenuOpenedFirst    bool       `json:"menuOpenedFirst"`
	MenuLabels         []string   `json:"menuLabels"`
	RangeCount         int        `json:"rangeCount"`
	ClearedByEsc       bool       `json:"clearedByEsc"`
	StretchedRange     []string   `json:"stretchedRange"`
	BoxUnderTheLine    bool       `json:"boxUnderTheLine"`
	QuotedBack         string     `json:"quotedBack"`
	EmptyRefuses       bool       `json:"emptyRefuses"`
	BoxClosed          bool       `json:"boxClosed"`
	NotedLines         []string   `json:"notedLines"`
	Kept               []keptNote `json:"kept"`
	Started            int        `json:"started"`
	ChipReads          string     `json:"chipReads"`
	Listed             []string   `json:"listed"`
	Trouble            string     `json:"trouble"`
	AfterReload        []string   `json:"afterReload"`
	StartedAfterReload int        `json:"startedAfterReload"`
	AfterRemove        []string   `json:"afterRemove"`
	Dropped            bool       `json:"dropped"`
	ReadingsLeft       int        `json:"readingsLeft"`
}

// On a phone, tapping a line number selects and stretches the range using the
// bottom bar (Ask, Note, Copy) without opening a popup menu over the code.
func TestRepoALineNumberOpensItsMenuAndNoteCanSpanARange(t *testing.T) {
	var got repoNotesShot
	runFixture(t, "reponotes.html", &got)

	if got.MenuOpenedFirst {
		t.Errorf("tapping a line number on a phone opened a popup menu (labels=%v)", got.MenuLabels)
	}
	if !got.ClearedByEsc || got.RangeCount != 3 || strings.Join(got.StretchedRange, ",") != "2,3" {
		t.Errorf("range stretch/Escape failed: rangeCount=%d cleared=%v stretched=%v", got.RangeCount, got.ClearedByEsc, got.StretchedRange)
	}
	if !got.BoxUnderTheLine {
		t.Error("the box is not under the end of the range it is about")
	}
	if !strings.Contains(got.QuotedBack, "2–3") {
		t.Errorf("the box quotes %q back — expected the range 2–3 in its heading", got.QuotedBack)
	}
	if !got.EmptyRefuses {
		t.Error("a note with nothing written in it can be saved: the service refuses it, and the screen should not offer it")
	}
	if !got.BoxClosed {
		t.Error("the box is still open after the note was saved")
	}
	if strings.Join(got.NotedLines, ",") != "2,3" {
		t.Errorf("the lines marked as noted are %v — the note spans lines 2 and 3", got.NotedLines)
	}
}

// The note carries the text of its line(s) and its range end. Without the quote
// the service refuses the reading outright.
func TestRepoANoteCarriesTheLineItStandsOn(t *testing.T) {
	var got repoNotesShot
	runFixture(t, "reponotes.html", &got)

	if len(got.Kept) != 1 {
		t.Fatalf("%d notes reached the panel — one was written", len(got.Kept))
	}
	note := got.Kept[0]
	if !strings.Contains(note.Quote, "func childEnv() {}") {
		t.Errorf("the note quotes %q: what went out is missing the line it was written on", note.Quote)
	}
	if note.Path != "pkg/env.go" || note.Line != 2 || note.EndLine != 3 {
		t.Errorf("the note stands at %s:%d-%d — expected pkg/env.go:2-3", note.Path, note.Line, note.EndLine)
	}
	if strings.TrimSpace(note.Text) == "" {
		t.Error("the note reached the panel with nothing written in it")
	}
	if got.Trouble != "" {
		t.Errorf("the reading did not reach the panel: %s", got.Trouble)
	}
	if got.Started != 1 {
		t.Errorf("the panel was asked for %d readings — the first note starts one, and one only", got.Started)
	}
}

// The file toolbar counts notes before opening their list.
func TestRepoTheNotesButtonCountsTheReading(t *testing.T) {
	var got repoNotesShot
	runFixture(t, "reponotes.html", &got)

	if !strings.Contains(got.ChipReads, "Notes") || !strings.Contains(got.ChipReads, "1") {
		t.Errorf("the chip reads %q — it names the list and counts what is in it", got.ChipReads)
	}
	if len(got.Listed) != 1 {
		t.Fatalf("the list holds %v — one note was written", got.Listed)
	}
	if !strings.Contains(got.Listed[0], "env.go") || !strings.Contains(got.Listed[0], ":2–3") {
		t.Errorf("the note reads %q — expected env.go:2–3", got.Listed[0])
	}
}

// A reload throws the tab away, and the reading has to survive it: the notes
// live in the panel, not in the page. And it has to be the same reading — a
// second one started beside the first is a shelf of halves.
func TestRepoTheReadingOutlivesTheTab(t *testing.T) {
	var got repoNotesShot
	runFixture(t, "reponotes.html", &got)

	if len(got.AfterReload) != 1 {
		t.Fatalf("after the reload the list holds %v — what was written was lost with the tab", got.AfterReload)
	}
	if !strings.Contains(got.AfterReload[0], "env.go") {
		t.Errorf("after the reload the note reads %q", got.AfterReload[0])
	}
	if got.StartedAfterReload != 1 {
		t.Errorf("%d readings were started: the reload picked up the one in hand rather than opening another", got.StartedAfterReload)
	}
}

// The last note taken back puts the reading down. A reading with nothing
// written on it is a name on a shelf saying a review happened when none did.
func TestRepoTheLastNoteTakenBackPutsTheReadingDown(t *testing.T) {
	var got repoNotesShot
	runFixture(t, "reponotes.html", &got)

	if len(got.AfterRemove) != 0 {
		t.Errorf("the note is still listed after it was taken back: %v", got.AfterRemove)
	}
	if !got.Dropped {
		t.Error("the empty reading was left on the shelf instead of being put down")
	}
	if got.ReadingsLeft != 0 {
		t.Errorf("%d readings are still kept by the panel", got.ReadingsLeft)
	}
}
