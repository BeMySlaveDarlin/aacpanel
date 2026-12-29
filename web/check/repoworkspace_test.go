package check

import (
	"slices"
	"testing"
)

type repoWorkspaceShot struct {
	Wide                     bool     `json:"wide"`
	TabsAfterCap             []string `json:"tabsAfterCap"`
	RoleTabs                 int      `json:"roleTabs"`
	SeparateClose            bool     `json:"separateClose"`
	TabUnderPointer          bool     `json:"tabUnderPointer"`
	TabArrowMoved            bool     `json:"tabArrowMoved"`
	MiddleClosed             bool     `json:"middleClosed"`
	PinnedSaved              bool     `json:"pinnedSaved"`
	TabsAfterReload          []string `json:"tabsAfterReload"`
	ModeAfterReload          string   `json:"modeAfterReload"`
	PinnedAfterReload        bool     `json:"pinnedAfterReload"`
	PhoneReopenedLast        string   `json:"phoneReopenedLast"`
	PhoneSingleBack          bool     `json:"phoneSingleBack"`
	PhoneSayFocused          bool     `json:"phoneSayFocused"`
	MissingClosed            bool     `json:"missingClosed"`
	Line1Truncated           bool     `json:"line1Truncated"`
	CopiedLineCount          int      `json:"copiedLineCount"`
	NextScrollTop            float64  `json:"nextScrollTop"`
	NextFirstLine            string   `json:"nextFirstLine"`
	BeforeAboveHunk          bool     `json:"beforeAboveHunk"`
	NextBelowHunk            bool     `json:"nextBelowHunk"`
	PrevScrollTop            float64  `json:"prevScrollTop"`
	JumpedLine               bool     `json:"jumpedLine"`
	AskedLineInView          bool     `json:"askedLineInView"`
	UnpinnedAboveComposer    bool     `json:"unpinnedAboveComposer"`
	PinnedAboveComposer      bool     `json:"pinnedAboveComposer"`
	StaleIgnored             bool     `json:"staleIgnored"`
	TreeHiddenWhileSearching bool     `json:"treeHiddenWhileSearching"`
	InitialHits              int      `json:"initialHits"`
	ExpandedHits             int      `json:"expandedHits"`
	SearchOpenedLine         bool     `json:"searchOpenedLine"`
	SearchKept               bool     `json:"searchKept"`
	SearchSelected           bool     `json:"searchSelected"`
	ExpandedKept             bool     `json:"expandedKept"`
	EmptyNamesOpenedFirstHit bool     `json:"emptyNamesOpenedFirstHit"`
	ClearedOnEscape          bool     `json:"clearedOnEscape"`
	RevealedDeep             bool     `json:"revealedDeep"`
	CompactedFolder          string   `json:"compactedFolder"`
	TreeArrowMoved           bool     `json:"treeArrowMoved"`
	OtherAskedOldPath        bool     `json:"otherAskedOldPath"`
	OtherWroteOldTabs        bool     `json:"otherWroteOldTabs"`
	WsTabsIntact             bool     `json:"wsTabsIntact"`
}

func TestRepoWorkspaceTabsPinSearchAndWindows(t *testing.T) {
	parallel(t)
	for _, shape := range []struct {
		name string
		run  func(*testing.T, string, any)
		wide bool
	}{
		{"desk", runWideFixture, true},
		{"phone", runFixture, false},
	} {
		t.Run(shape.name, func(t *testing.T) {
			var got repoWorkspaceShot
			shape.run(t, "repoworkspace.html", &got)
			if len(got.TabsAfterCap) != 8 {
				t.Fatalf("tabs after opening 9 = %v, want 8", got.TabsAfterCap)
			}
			if slices.Contains(got.TabsAfterCap, "f1.go") || slices.Contains(got.TabsAfterCap, "f3.go") == false || !slices.Contains(got.TabsAfterCap, "f2.go") || !slices.Contains(got.TabsAfterCap, "f9.go") {
				t.Errorf("LRU eviction wrong: %v (want f1 evicted, f2 kept, f9 added)", got.TabsAfterCap)
			}
			if len(got.TabsAfterReload) == 0 || !slices.Contains(got.TabsAfterReload, "f9.go") || got.ModeAfterReload != "Changes" {
				t.Errorf("tabs/mode did not survive reload: tabs=%v mode=%q", got.TabsAfterReload, got.ModeAfterReload)
			}
			if shape.wide {
				if got.RoleTabs != 8 || !got.SeparateClose || !got.TabArrowMoved || !got.MiddleClosed {
					t.Errorf("tabbar contract broken: roleTabs=%d separateClose=%v arrowMoved=%v middleClosed=%v", got.RoleTabs, got.SeparateClose, got.TabArrowMoved, got.MiddleClosed)
				}
				if !got.TabUnderPointer {
					t.Error("a long file squeezed the row of tabs: a press on a tab does not land on it")
				}
				if !got.PinnedSaved || !got.PinnedAfterReload {
					t.Errorf("Pin did not persist across reload: saved=%v after=%v", got.PinnedSaved, got.PinnedAfterReload)
				}
			} else {
				if got.PhoneReopenedLast != "f9.go" || !got.PhoneSingleBack || !got.PhoneSayFocused {
					t.Errorf("phone contract broken: reopened=%q singleBack=%v sayFocused=%v", got.PhoneReopenedLast, got.PhoneSingleBack, got.PhoneSayFocused)
				}
			}
			if !got.MissingClosed {
				t.Error("missing file did not close its tab")
			}
			if !got.Line1Truncated || got.CopiedLineCount != 500 {
				t.Errorf("truncate/copy broken: truncated=%v copiedLines=%d (want 500)", got.Line1Truncated, got.CopiedLineCount)
			}
			if !got.AskedLineInView {
				t.Error("a file opened at a line shows another part of it: the line asked for is off the screen")
			}
			if got.NextFirstLine != "201" || got.NextScrollTop != 0 || got.PrevScrollTop != 0 || !got.JumpedLine || !got.BeforeAboveHunk || !got.NextBelowHunk {
				t.Errorf("window navigation broken: nextFirst=%q nextScroll=%v prevScroll=%v jumped=%v beforeAbove=%v nextBelow=%v",
					got.NextFirstLine, got.NextScrollTop, got.PrevScrollTop, got.JumpedLine, got.BeforeAboveHunk, got.NextBelowHunk)
			}
			if shape.wide && (!got.UnpinnedAboveComposer || !got.PinnedAboveComposer) {
				t.Errorf("panel overlapped composer: unpinnedAbove=%v pinnedAbove=%v", got.UnpinnedAboveComposer, got.PinnedAboveComposer)
			}
			if !got.StaleIgnored || !got.TreeHiddenWhileSearching || got.InitialHits != 4 || got.ExpandedHits != 6 ||
				!got.SearchOpenedLine || !got.SearchKept || !got.SearchSelected || !got.ExpandedKept || !got.EmptyNamesOpenedFirstHit || !got.ClearedOnEscape {
				t.Errorf("search broken: stale=%v hiddenTree=%v init=%d exp=%d open=%v kept=%v sel=%v expKept=%v emptyOpen=%v esc=%v",
					got.StaleIgnored, got.TreeHiddenWhileSearching, got.InitialHits, got.ExpandedHits,
					got.SearchOpenedLine, got.SearchKept, got.SearchSelected, got.ExpandedKept, got.EmptyNamesOpenedFirstHit, got.ClearedOnEscape)
			}
			if !got.RevealedDeep || got.CompactedFolder != "a/b" || !got.TreeArrowMoved {
				t.Errorf("tree broken: revealed=%v compacted=%q arrowMoved=%v", got.RevealedDeep, got.CompactedFolder, got.TreeArrowMoved)
			}
			if got.OtherAskedOldPath || got.OtherWroteOldTabs || !got.WsTabsIntact {
				t.Errorf("conversation switch leaked tabs: otherAsked=%v otherWrote=%v wsIntact=%v", got.OtherAskedOldPath, got.OtherWroteOldTabs, got.WsTabsIntact)
			}
		})
	}
}
