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
	} `json:"entries"`
	Badges []struct {
		Cls string `json:"cls"`
		Num string `json:"num"`
	} `json:"badges"`
}

type mindFoldOut struct {
	Wide            bool          `json:"wide"`
	Initial         mindFoldState `json:"initial"`
	SheetCalls      []string      `json:"sheetCalls"`
	ExpandedOne     mindFoldState `json:"expandedOne"`
	AfterLive       mindFoldState `json:"afterLive"`
	ExpandedTwo     mindFoldState `json:"expandedTwo"`
	CollapsedOne    mindFoldState `json:"collapsedOne"`
	AfterClose      mindFoldState `json:"afterClose"`
	AfterChainThree mindFoldState `json:"afterChainThree"`
	ExpandedThree   mindFoldState `json:"expandedThree"`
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
				!strings.Contains(init.Minds[2], "Chain two first para") {
				t.Fatalf("initial visible minds = %q, want 3 head/lone thoughts", init.Minds)
			}
			for _, hidden := range []string{
				"Chain one beta", "Chain one gamma",
				"Chain two second para", "Chain two third para", "Chain two block two",
			} {
				if strings.Contains(init.ColText, hidden) {
					t.Errorf("collapsed follower %q leaked into initial column: %q", hidden, init.ColText)
				}
			}
			wantBtns := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more (3)", Expanded: "false", Pos: 10},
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
				if len(init.Entries) != 1 || init.Entries[0].Sum != "1 command · 1 file" {
					t.Errorf("desktop timeline entries = %+v, want [1 command · 1 file]", init.Entries)
				}
				if want := []string{"Bash make front", "Read timeline.js"}; !slices.Equal(got.SheetCalls, want) {
					t.Errorf("calls sheet from merged collapsed entry = %v, want %v", got.SheetCalls, want)
				}
			} else {
				if len(init.Badges) != 2 || !strings.Contains(init.Badges[0].Cls, "k-bash") || init.Badges[0].Num != "1" ||
					!strings.Contains(init.Badges[1].Cls, "k-files") || init.Badges[1].Num != "1" {
					t.Errorf("phone timeline badges = %+v, want [k-bash:1, k-files:1]", init.Badges)
				}
				if want := []string{"Read timeline.js"}; !slices.Equal(got.SheetCalls, want) {
					t.Errorf("calls sheet from collapsed mark = %v, want %v", got.SheetCalls, want)
				}
			}

			// 2. Expanding chain 1 reveals all 3 blocks and moves Show less to the last block (pos 6).
			exp1 := got.ExpandedOne
			wantBtnsExp1 := []mindFoldBtn{
				{Text: "Show less", Expanded: "true", Pos: 6},
				{Text: "Show more (3)", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(exp1.Buttons, wantBtnsExp1) {
				t.Fatalf("after expand chain 1 buttons = %+v, want %+v", exp1.Buttons, wantBtnsExp1)
			}
			for _, shown := range []string{"Chain one alpha", "Chain one beta", "Chain one gamma"} {
				if !strings.Contains(exp1.ColText, shown) {
					t.Errorf("after expand chain 1 missing %q", shown)
				}
			}
			if strings.Contains(exp1.ColText, "Chain two second para") || strings.Contains(exp1.ColText, "Chain two block two") {
				t.Errorf("expanding chain 1 leaked chain 2 paragraphs")
			}
			if len(exp1.Tags) != 3 {
				t.Errorf("thinking tags after expand = %q, want 3 (one per run)", exp1.Tags)
			}
			if len(exp1.Folded) != 1 || exp1.Folded[0].Pos != 11 {
				t.Errorf("folded after expand chain 1 = %+v, want only pos 11", exp1.Folded)
			}
			if got.Wide && (len(exp1.Entries) != 2 || exp1.Entries[0].Sum != "1 command" || exp1.Entries[1].Sum != "1 file") {
				t.Errorf("desktop entries after expand = %+v, want [1 command, 1 file]", exp1.Entries)
			}

			// 3. Live SSE thought appended to chain 2 folds into chain 2 and increments its paragraph counter.
			live := got.AfterLive
			wantBtnsLive := []mindFoldBtn{
				{Text: "Show less", Expanded: "true", Pos: 6},
				{Text: "Show more (5)", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(live.Buttons, wantBtnsLive) {
				t.Fatalf("after live turn buttons = %+v, want %+v", live.Buttons, wantBtnsLive)
			}
			for _, hidden := range []string{"Chain two second para", "Chain two block two", "Chain two live para one", "Chain two live para two"} {
				if strings.Contains(live.ColText, hidden) {
					t.Errorf("live paragraph %q rendered instead of folding into collapsed chain 2", hidden)
				}
			}
			if len(live.Folded) != 2 || live.Folded[0].Pos != 11 || live.Folded[1].Pos != 12 || live.Folded[1].Height != 0 {
				t.Errorf("folded after live turn = %+v, want zero-height pos [11 12]", live.Folded)
			}

			// 4. Expanding chain 2 and collapsing chain 1 keep independent states, with Show less under each chain's last block.
			exp2 := got.ExpandedTwo
			if len(exp2.Folded) != 0 {
				t.Errorf("folded when both chains expanded = %+v, want empty", exp2.Folded)
			}
			wantBtnsExp2 := []mindFoldBtn{
				{Text: "Show less", Expanded: "true", Pos: 6},
				{Text: "Show less", Expanded: "true", Pos: 12},
			}
			if !slices.Equal(exp2.Buttons, wantBtnsExp2) {
				t.Fatalf("after expand chain 2 buttons = %+v, want %+v", exp2.Buttons, wantBtnsExp2)
			}
			for _, shown := range []string{
				"Chain two first para", "Chain two second para with code:", "const a = 1;", "const b = 2;",
				"Chain two third para", "Chain two block two", "Chain two live para one", "Chain two live para two",
			} {
				if !strings.Contains(exp2.ColText, shown) {
					t.Errorf("after expand chain 2 missing %q", shown)
				}
			}

			col1 := got.CollapsedOne
			wantBtnsCol1 := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show less", Expanded: "true", Pos: 12},
			}
			if !slices.Equal(col1.Buttons, wantBtnsCol1) {
				t.Fatalf("after collapse chain 1 buttons = %+v, want %+v", col1.Buttons, wantBtnsCol1)
			}
			if strings.Contains(col1.ColText, "Chain one beta") || strings.Contains(col1.ColText, "Chain one gamma") {
				t.Errorf("collapsed chain 1 still shows follower text")
			}
			if !strings.Contains(col1.ColText, "Chain two live para two") {
				t.Errorf("collapsing chain 1 closed chain 2")
			}
			if len(col1.Folded) != 2 || col1.Folded[0].Pos != 4 || col1.Folded[1].Pos != 6 ||
				col1.Folded[0].Height != 0 || col1.Folded[1].Height != 0 {
				t.Errorf("folded after collapse chain 1 = %+v, want zero-height pos [4 6]", col1.Folded)
			}
			if got.Wide && (len(col1.Entries) != 1 || col1.Entries[0].Sum != "1 command · 1 file") {
				t.Errorf("desktop entries after collapsing chain 1 = %+v, want [1 command · 1 file]", col1.Entries)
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

			// 6. An open chain drops its count once another prose row closes it, and a new single multi-paragraph block folds after its first paragraph.
			closed := got.AfterClose
			wantBtnsClosed := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more", Expanded: "false", Pos: 10},
			}
			if !slices.Equal(closed.Buttons, wantBtnsClosed) {
				t.Fatalf("after closing chain 2 buttons = %+v, want %+v", closed.Buttons, wantBtnsClosed)
			}
			if !strings.Contains(closed.ColText, "Third answer closes chain two.") ||
				strings.Contains(closed.ColText, "Chain two second para") ||
				strings.Contains(closed.ColText, "Chain two live para two") {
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
				{Text: "Show more (2)", Expanded: "false", Pos: 14},
			}
			if !slices.Equal(c3.Buttons, wantBtnsThree) {
				t.Fatalf("after chain 3 buttons = %+v, want %+v", c3.Buttons, wantBtnsThree)
			}
			if !strings.Contains(c3.ColText, "Chain three para one") ||
				strings.Contains(c3.ColText, "Chain three para two") ||
				strings.Contains(c3.ColText, "Chain three para three") {
				t.Errorf("after chain 3 col = %q", c3.ColText)
			}

			exp3 := got.ExpandedThree
			wantBtnsExp3 := []mindFoldBtn{
				{Text: "Show more", Expanded: "false", Pos: 2},
				{Text: "Show more", Expanded: "false", Pos: 10},
				{Text: "Show less", Expanded: "true", Pos: 14},
			}
			if !slices.Equal(exp3.Buttons, wantBtnsExp3) {
				t.Fatalf("after expand chain 3 buttons = %+v, want %+v", exp3.Buttons, wantBtnsExp3)
			}
			for _, shown := range []string{"Chain three para one", "Chain three para two", "Chain three para three"} {
				if !strings.Contains(exp3.ColText, shown) {
					t.Errorf("after expand chain 3 missing %q", shown)
				}
			}
		})
	}
}
