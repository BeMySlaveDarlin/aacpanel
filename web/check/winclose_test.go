package check

import (
	"regexp"
	"strings"
	"testing"
)

type headShot struct {
	HasClose       bool   `json:"hasClose"`
	CloseLabel     string `json:"closeLabel"`
	CloseInTools   bool   `json:"closeInTools"`
	CloseAfterBody bool   `json:"closeAfterBody"`
	HasBack        bool   `json:"hasBack"`
	HasChevron     bool   `json:"hasChevron"`
	BackBeforeBody bool   `json:"backBeforeBody"`
}

type winCloseShot struct {
	Wide              bool     `json:"wide"`
	NonProfile        headShot `json:"nonProfile"`
	NonProfileClosed  int      `json:"nonProfileClosed"`
	Profile           headShot `json:"profile"`
	ProfileBackClosed int      `json:"profileBackClosed"`
	InSheet           struct {
		headShot
		CloseButtons int `json:"closeButtons"`
	} `json:"inSheet"`
	LayerScrim struct {
		InnerStay               bool   `json:"innerStay"`
		DragStay                bool   `json:"dragStay"`
		CleanClosed             bool   `json:"cleanClosed"`
		DirtyAsk                string `json:"dirtyAsk"`
		DirtyStayBeforeDiscard  bool   `json:"dirtyStayBeforeDiscard"`
		DirtyStillOpenAfterStay bool   `json:"dirtyStillOpenAfterStay"`
		DirtyClosedOnDiscard    bool   `json:"dirtyClosedOnDiscard"`
	} `json:"layerScrim"`
	JournalScrimClosed bool `json:"journalScrimClosed"`
	MapNoteScrim       struct {
		Stayed bool `json:"stayed"`
		Closed bool `json:"closed"`
	} `json:"mapNoteScrim"`
	ColsScrim struct {
		Stayed               bool   `json:"stayed"`
		CleanClosed          bool   `json:"cleanClosed"`
		DirtyAsk             string `json:"dirtyAsk"`
		DirtyStayed          bool   `json:"dirtyStayed"`
		KeptAfterStay        bool   `json:"keptAfterStay"`
		DirtyClosedOnDiscard bool   `json:"dirtyClosedOnDiscard"`
	} `json:"colsScrim"`
	SettingsScrim struct {
		DragStay bool `json:"dragStay"`
		Closed   bool `json:"closed"`
	} `json:"settingsScrim"`
	FormScrim struct {
		DragStay bool `json:"dragStay"`
		Closed   bool `json:"closed"`
	} `json:"formScrim"`
}

// Non-profile layer windows show a close cross on the right without a left
// chevron, profile pages keep the back chevron on the left, and an in-sheet
// step never stacks a second cross beside the sheet's own.
func TestLayerHeadersCloseOnTheRightExceptProfiles(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{{"phone", runFixture}, {"desk", runWideFixture}} {
		t.Run(screen.name, func(t *testing.T) {
			var got winCloseShot
			screen.run(t, "winclose.html", &got)

			np := got.NonProfile
			if !np.HasClose || np.CloseLabel != "close" || !np.CloseInTools || !np.CloseAfterBody || np.HasBack || np.HasChevron {
				t.Errorf("non-profile header = %+v — expected close cross on the right with no back chevron", np)
			}
			if got.NonProfileClosed != 1 {
				t.Errorf("clicking the header close button fired onBack %d times, expected 1", got.NonProfileClosed)
			}

			pf := got.Profile
			if !pf.HasBack || !pf.HasChevron || !pf.BackBeforeBody || pf.HasClose {
				t.Errorf("profile header = %+v — expected back chevron on the left with no close cross", pf)
			}
			if got.ProfileBackClosed != 1 {
				t.Errorf("clicking the profile back button fired leave %d times, expected 1", got.ProfileBackClosed)
			}

			sh := got.InSheet
			if !sh.HasBack || !sh.HasChevron || sh.HasClose || sh.CloseButtons != 1 {
				t.Errorf("in-sheet step header = %+v — expected left chevron and a single sheet close button", sh)
			}
		})
	}
}

// Every dimmed modal closes on a scrim click, ignores clicks and drags that
// start inside the dialog, and asks before leaving unsaved edits behind.
func TestDimmedPopupsCloseOnScrimWithoutLosingEdits(t *testing.T) {
	var got winCloseShot
	runWideFixture(t, "winclose.html", &got)

	ls := got.LayerScrim
	if !ls.InnerStay || !ls.DragStay || !ls.CleanClosed {
		t.Errorf("Layer scrim: %+v — expected inner click and drag-out to stay and clean scrim click to close", ls)
	}
	if ls.DirtyAsk != "1 change not saved" || !ls.DirtyStayBeforeDiscard || !ls.DirtyStillOpenAfterStay || !ls.DirtyClosedOnDiscard {
		t.Errorf("Layer scrim with unsaved edit: %+v — expected leave confirmation before discarding", ls)
	}
	if !got.JournalScrimClosed {
		t.Error("JournalLayer did not close on a scrim click")
	}

	if !got.MapNoteScrim.Stayed || !got.MapNoteScrim.Closed {
		t.Errorf("MapSettings note scrim: %+v — expected drag-out to stay and scrim click to close", got.MapNoteScrim)
	}

	cs := got.ColsScrim
	if !cs.Stayed || !cs.CleanClosed {
		t.Errorf("SettingsColumns scrim: %+v — expected inner click and drag-out to stay and clean scrim click to close", cs)
	}
	if cs.DirtyAsk != "1 change not saved" || !cs.DirtyStayed || !cs.KeptAfterStay || !cs.DirtyClosedOnDiscard {
		t.Errorf("SettingsColumns scrim with unsaved edit: %+v — expected leave confirmation before discarding", cs)
	}

	if !got.SettingsScrim.DragStay || !got.SettingsScrim.Closed {
		t.Errorf("Settings modal scrim: %+v — expected drag-out to stay and scrim click to close", got.SettingsScrim)
	}
	if !got.FormScrim.DragStay || !got.FormScrim.Closed {
		t.Errorf("FormLayer modal scrim: %+v — expected drag-out to stay and scrim click to close", got.FormScrim)
	}
}

// Only profile screens, in-sheet steps and the detail step of a plugin page
// pass back to BackHead; every other layer screen defaults to the right-side
// close cross.
func TestBackHeadBoundaryMatchesProfilesAndSheetSteps(t *testing.T) {
	files := srcFiles(t)
	inSheetSteps := map[string]bool{
		"src/screens/chat/calls.js": true,
		"src/screens/chat/flow.js":  true,
		"src/screens/chat/look.js":  true,
		// A detail opened inside a plugin page goes back to its list.
		"src/screens/plugins/detailhead.js": true,
	}
	tag := regexp.MustCompile(`<\$\{BackHead\}([^>]*)>`)
	quoted := regexp.MustCompile(`"[^"]*"`)
	backAttr := regexp.MustCompile(`(?:\s|^)back(?:\s|=|$)`)
	found := 0
	for path, body := range files {
		if path == "src/ui/back.js" {
			continue
		}
		clean := withoutComments(body)
		for _, m := range tag.FindAllStringSubmatch(clean, -1) {
			found++
			attrs := quoted.ReplaceAllString(m[1], "")
			hasBack := backAttr.MatchString(attrs)
			wantBack := strings.HasPrefix(path, "src/screens/profiles/") || inSheetSteps[path]
			if hasBack != wantBack {
				t.Errorf("%s: BackHead back=%v, want %v (%s)", path, hasBack, wantBack, strings.TrimSpace(attrs))
			}
		}
	}
	if found == 0 {
		t.Fatal("no BackHead usages found — the check guards the wrong pattern")
	}
}
