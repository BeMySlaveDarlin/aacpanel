package check

import (
	"slices"
	"strings"
	"testing"
)

type mindFoldBtn struct {
	Text     string `json:"text"`
	Expanded string `json:"expanded"`
	Pos      int    `json:"pos"`
}

type mindFoldedRow struct {
	Pos    int `json:"pos"`
	Height int `json:"height"`
	Top    int `json:"top"`
	Minds  int `json:"minds"`
}

type mindFoldState struct {
	ColText     string          `json:"colText"`
	Minds       []string        `json:"minds"`
	Tags        []string        `json:"tags"`
	Buttons     []mindFoldBtn   `json:"buttons"`
	Folded      []mindFoldedRow `json:"folded"`
	Head2Bottom int             `json:"head2Bottom"`
	GapAfter    int             `json:"gapAfterFold"`
	NormalGap   int             `json:"normalGap"`
	Entries     []struct {
		Sum string `json:"sum"`
		Top int    `json:"top"`
	} `json:"entries"`
	Badges []struct {
		Cls string `json:"cls"`
		Num string `json:"num"`
	} `json:"badges"`
}

type mindFoldOut struct {
	Wide            bool          `json:"wide"`
	Initial         mindFoldState `json:"initial"`
	SheetCall       string        `json:"sheetCall"`
	ExpandedOne     mindFoldState `json:"expandedOne"`
	AfterLive       mindFoldState `json:"afterLive"`
	ExpandedTwo     mindFoldState `json:"expandedTwo"`
	CollapsedOne    mindFoldState `json:"collapsedOne"`
	AfterClose      mindFoldState `json:"afterClose"`
	AfterChainThree mindFoldState `json:"afterChainThree"`
	SearchHit       struct {
		Count string `json:"count"`
		Now   []int  `json:"now"`
	} `json:"searchHit"`
	SearchCollapsed struct {
		Count string `json:"count"`
		All   []int  `json:"all"`
	} `json:"searchCollapsed"`
	PaintMindThrew bool `json:"paintMindThrew"`
}

// Consecutive thinking blocks fold after the first block under a toggle button,
// leaving single thoughts without a button, keeping collapsed follower rows at
// zero height so timeline marks stay intact, folding newly arrived live thoughts
// into collapsed chains, maintaining independent chain states, and keeping search safe.
func TestMindChainCollapsesAfterFirstBlock(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{
		{"phone", runFixture},
		{"desktop", runWideFixture},
	} {
		t.Run(screen.name, func(t *testing.T) {
			parallel(t)
			var got mindFoldOut
			screen.run(t, "mindfold.html", &got)

			// 1. Initial collapsed state: 3-block chain, lone thought without button, 2-block chain.
			init := got.Initial
			if len(init.Minds) != 3 ||
				!strings.Contains(init.Minds[0], "Chain one alpha") ||
				!strings.Contains(init.Minds[1], "Lone thought before follow-up.") ||
				!strings.Contains(init.Minds[2], "Chain two first") {
				t.Fatalf("initial visible minds = %q, want 3 head/lone thoughts", init.Minds)
			}
			for _, hidden := range []string{"Chain one beta", "Chain one gamma", "Chain two second"} {
				if strings.Contains(init.ColText, hidden) {
					t.Errorf("collapsed follower %q leaked into initial column: %q", hidden, init.ColText)
				}
			}
			wantBtns := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more (1)", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(init.Buttons, wantBtns) {
				t.Fatalf("initial buttons = %+v, want %+v", init.Buttons, wantBtns)
			}
			if len(init.Folded) != 3 || init.Folded[0].Pos != 4 || init.Folded[1].Pos != 6 || init.Folded[2].Pos != 11 {
				t.Fatalf("initial folded rows = %+v, want pos [4 6 11]", init.Folded)
			}
			for _, f := range init.Folded {
				if f.Height != 0 || f.Minds != 0 {
					t.Errorf("folded row %+v is not zero-height or rendered mind content", f)
				}
			}
			if diff := init.GapAfter - init.NormalGap; diff < -1 || diff > 1 {
				t.Errorf("gap after folded chain = %d, want %d (+/- 1px subpixel tolerance)", init.GapAfter, init.NormalGap)
			}

			// Tool runs between collapsed thoughts stay intact on the timeline.
			if got.Wide {
				if len(init.Entries) != 2 || init.Entries[0].Sum != "1 command" || init.Entries[1].Sum != "1 file" {
					t.Errorf("desktop timeline entries = %+v, want [1 command, 1 file]", init.Entries)
				}
			} else {
				if len(init.Badges) != 2 || !strings.Contains(init.Badges[0].Cls, "k-bash") || init.Badges[0].Num != "1" ||
					!strings.Contains(init.Badges[1].Cls, "k-files") || init.Badges[1].Num != "1" {
					t.Errorf("phone timeline badges = %+v, want [k-bash:1, k-files:1]", init.Badges)
				}
			}
			if got.SheetCall != "Read timeline.js" {
				t.Errorf("calls sheet from collapsed mark = %q, want Read timeline.js", got.SheetCall)
			}

			// 2. Expanding chain 1 reveals all 3 blocks and switches only button 1 to Show less.
			exp1 := got.ExpandedOne
			wantBtnsExp1 := []mindFoldBtn{
				{Text: "Show less", Expanded: "true", Pos: 2},
				{Text: "Show more (1)", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(exp1.Buttons, wantBtnsExp1) {
				t.Fatalf("after expand chain 1 buttons = %+v, want %+v", exp1.Buttons, wantBtnsExp1)
			}
			for _, shown := range []string{"Chain one alpha", "Chain one beta", "Chain one gamma"} {
				if !strings.Contains(exp1.ColText, shown) {
					t.Errorf("after expand chain 1 missing %q", shown)
				}
			}
			if strings.Contains(exp1.ColText, "Chain two second") {
				t.Errorf("expanding chain 1 leaked chain 2 follower")
			}
			if len(exp1.Tags) != 3 {
				t.Errorf("thinking tags after expand = %q, want 3 (one per run)", exp1.Tags)
			}
			if len(exp1.Folded) != 1 || exp1.Folded[0].Pos != 11 {
				t.Errorf("folded after expand chain 1 = %+v, want only pos 11", exp1.Folded)
			}
			if got.Wide && len(exp1.Entries) == 2 && exp1.Entries[1].Top <= init.Entries[1].Top {
				t.Errorf("desktop second timeline entry did not move down on expand: before=%d after=%d",
					init.Entries[1].Top, exp1.Entries[1].Top)
			}

			// 3. Live SSE thought appended to chain 2 folds into chain 2 and increments its counter.
			live := got.AfterLive
			wantBtnsLive := []mindFoldBtn{
				{Text: "Show less", Expanded: "true", Pos: 2},
				{Text: "Show more (2)", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(live.Buttons, wantBtnsLive) {
				t.Fatalf("after live turn buttons = %+v, want %+v", live.Buttons, wantBtnsLive)
			}
			if strings.Contains(live.ColText, "Chain two second") || strings.Contains(live.ColText, "Chain two third live") {
				t.Errorf("live thought rendered instead of folding into collapsed chain 2")
			}
			if len(live.Folded) != 2 || live.Folded[0].Pos != 11 || live.Folded[1].Pos != 12 || live.Folded[1].Height != 0 {
				t.Errorf("folded after live turn = %+v, want zero-height pos [11 12]", live.Folded)
			}

			// 4. Expanding chain 2 and collapsing chain 1 keep independent states.
			exp2 := got.ExpandedTwo
			if len(exp2.Folded) != 0 {
				t.Errorf("folded when both chains expanded = %+v, want empty", exp2.Folded)
			}
			for _, shown := range []string{"Chain two first", "Chain two second", "Chain two third live"} {
				if !strings.Contains(exp2.ColText, shown) {
					t.Errorf("after expand chain 2 missing %q", shown)
				}
			}

			col1 := got.CollapsedOne
			wantBtnsCol1 := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show less", Expanded: "true", Pos: 10},
			}
			if !slices.Equal(col1.Buttons, wantBtnsCol1) {
				t.Fatalf("after collapse chain 1 buttons = %+v, want %+v", col1.Buttons, wantBtnsCol1)
			}
			if strings.Contains(col1.ColText, "Chain one beta") || strings.Contains(col1.ColText, "Chain one gamma") {
				t.Errorf("collapsed chain 1 still shows follower text")
			}
			if !strings.Contains(col1.ColText, "Chain two third live") {
				t.Errorf("collapsing chain 1 closed chain 2")
			}
			if len(col1.Folded) != 2 || col1.Folded[0].Pos != 4 || col1.Folded[1].Pos != 6 ||
				col1.Folded[0].Height != 0 || col1.Folded[1].Height != 0 {
				t.Errorf("folded after collapse chain 1 = %+v, want zero-height pos [4 6]", col1.Folded)
			}

			// 5. Search keeps working when chains are collapsed and never crashes on mind hits.
			if got.SearchHit.Count != "1 of 1" || !slices.Equal(got.SearchHit.Now, []int{7}) {
				t.Errorf("search hit with collapsed chains = %+v, want 1 of 1 at pos 7", got.SearchHit)
			}
			if got.SearchCollapsed.Count != "No matches" || len(got.SearchCollapsed.All) != 0 {
				t.Errorf("search folded thought = %+v, want No matches / 0 marks", got.SearchCollapsed)
			}
			if got.PaintMindThrew {
				t.Error("paint() threw on synthetic mind match")
			}

			// 6. An open chain drops its count once another prose row closes it, and a new trailing chain gets its own count.
			closed := got.AfterClose
			wantBtnsClosed := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(closed.Buttons, wantBtnsClosed) {
				t.Fatalf("after closing chain 2 buttons = %+v, want %+v", closed.Buttons, wantBtnsClosed)
			}
			if !strings.Contains(closed.ColText, "Third answer closes chain two.") ||
				strings.Contains(closed.ColText, "Chain two second") ||
				strings.Contains(closed.ColText, "Chain two third live") {
				t.Errorf("after closing chain 2 col = %q", closed.ColText)
			}
			if len(closed.Folded) != 4 || closed.Folded[2].Pos != 11 || closed.Folded[3].Pos != 12 ||
				closed.Folded[2].Height != 0 || closed.Folded[3].Height != 0 {
				t.Errorf("folded after closing chain 2 = %+v, want zero-height [4 6 11 12]", closed.Folded)
			}

			c3 := got.AfterChainThree
			wantBtnsThree := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more", Expanded: "false", Pos: 10},
				{Text: "Show more (1)", Expanded: "false", Pos: 14},
			}
			if !slices.Equal(c3.Buttons, wantBtnsThree) {
				t.Fatalf("after chain 3 buttons = %+v, want %+v", c3.Buttons, wantBtnsThree)
			}
			if !strings.Contains(c3.ColText, "Chain three first") || strings.Contains(c3.ColText, "Chain three second") {
				t.Errorf("after chain 3 col = %q", c3.ColText)
			}
			if len(c3.Folded) != 5 || c3.Folded[4].Pos != 15 || c3.Folded[4].Height != 0 {
				t.Errorf("folded after chain 3 = %+v, want pos 15 at zero height", c3.Folded)
			}
		})
	}
}
