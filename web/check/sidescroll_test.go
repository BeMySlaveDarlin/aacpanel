package check

import (
	"math"
	"testing"
)

// barSight is the second bar of a wide box as the fixture found it: whether
// the page has one, whether it shows, where its bottom stands, how far it is
// off the box sideways and in width, how its range differs from the box's, and
// what a pointer at its middle takes.
type barSight struct {
	Present bool    `json:"present"`
	Shown   bool    `json:"shown"`
	Bottom  float64 `json:"bottom"`
	Left    float64 `json:"left"`
	Width   float64 `json:"width"`
	Range   float64 `json:"range"`
	OnTop   bool    `json:"onTop"`
	Over    string  `json:"over"`
}

// dockSight is the bar of the brief's table and the dock under it.
type dockSight struct {
	barSight
	Dock       float64 `json:"dock"`
	DockHeight float64 `json:"dockHeight"`
}

type sideScrollShot struct {
	Fine bool `json:"fine"`
	Feed struct {
		Scrollable float64  `json:"scrollable"`
		Above      barSight `json:"above"`
		Middle     struct {
			barSight
			Edge  float64 `json:"edge"`
			Floor float64 `json:"floor"`
		} `json:"middle"`
		BarMoves   float64  `json:"barMoves"`
		BoxMoves   float64  `json:"boxMoves"`
		Wheel      float64  `json:"wheel"`
		OwnInSight barSight `json:"ownInSight"`
		Back       struct {
			Shown bool     `json:"shown"`
			Box   float64  `json:"box"`
			Bar   *float64 `json:"bar"`
		} `json:"back"`
		Narrow barSight `json:"narrow"`
		Grown  struct {
			barSight
			Same       bool    `json:"same"`
			Scrollable float64 `json:"scrollable"`
			Resized    float64 `json:"resized"`
		} `json:"grown"`
	} `json:"feed"`
	File struct {
		Scrollable float64 `json:"scrollable"`
		Top        struct {
			barSight
			Edge float64 `json:"edge"`
		} `json:"top"`
		End barSight `json:"end"`
	} `json:"file"`
	Brief struct {
		Wide   dockSight `json:"wide"`
		Narrow dockSight `json:"narrow"`
	} `json:"brief"`
}

func sideScroll(t *testing.T) sideScrollShot {
	t.Helper()
	var got sideScrollShot
	runWideFixture(t, "sidescroll.html", &got)
	if !got.Fine {
		t.Fatal("the desk run is not told it has a pointer that aims: nothing below is about a desk")
	}
	return got
}

// barUnder checks a shown bar is the box's: under it, as wide as it, with the
// same distance to scroll, and the thing a pointer at its middle takes.
func barUnder(t *testing.T, where string, s barSight) {
	t.Helper()
	if math.Abs(s.Left) > 1 || math.Abs(s.Width) > 1 {
		t.Errorf("%s: the bar stands %.1f px off the table and is %.1f px off its width", where, s.Left, s.Width)
	}
	if math.Abs(s.Range) > 1 {
		t.Errorf("%s: the bar scrolls %.1f px more than the table, so its thumb is not the table's", where, s.Range)
	}
	if !s.OnTop {
		t.Errorf("%s: a pointer at the middle of the bar takes %q, not the bar", where, s.Over)
	}
}

// A table in an answer that is taller than the feed keeps its bar below it,
// and a mouse with one wheel has no other way across. While the table is on
// the screen and its bar is not, a second bar rides the bottom of the feed,
// above the composer, and the two move together; the wheel over it moves the
// table. Where the table's own bar is in sight, where the table is off the
// screen, and where it is narrow, there is none.
func TestAWideTableInTheFeedCarriesItsBarInSight(t *testing.T) {
	got := sideScroll(t)
	f := got.Feed
	if f.Scrollable <= 0 {
		t.Fatalf("the table of the fixture is not wider than its plate (%v): there is nothing to scroll", f.Scrollable)
	}
	if !f.Above.Present {
		t.Fatal("a wide table in the feed has no second bar at a desk")
	}
	if f.Above.Shown {
		t.Error("the bar shows while its table is off the screen")
	}
	if !f.Middle.Shown {
		t.Fatal("a table with its top in sight and its bar below the feed shows no second bar")
	}
	if math.Abs(f.Middle.Bottom-f.Middle.Edge) > 1 {
		t.Errorf("the bar ends at %.1f, not at the bottom of the feed %.1f", f.Middle.Bottom, f.Middle.Edge)
	}
	if f.Middle.Bottom > f.Middle.Floor+0.5 {
		t.Errorf("the bar reaches %.1f, below the top of the composer %.1f", f.Middle.Bottom, f.Middle.Floor)
	}
	barUnder(t, "in the feed", f.Middle.barSight)
	if f.BarMoves != 200 {
		t.Errorf("the bar was moved to 200 and the table went to %v", f.BarMoves)
	}
	if f.BoxMoves != 350 {
		t.Errorf("the table was moved to 350 and the bar went to %v", f.BoxMoves)
	}
	if f.Wheel != 470 {
		t.Errorf("a wheel of 120 over the bar left the table at %v, expected 470", f.Wheel)
	}
	if f.OwnInSight.Shown {
		t.Error("the second bar shows while the table's own bar is in sight: two bars")
	}
	if !f.Narrow.Present || f.Narrow.Shown {
		t.Errorf("a narrow table: bar on the page %v, shown %v; expected one, hidden", f.Narrow.Present, f.Narrow.Shown)
	}
}

// A table read to its end is moved across by its own bar, and the reader goes
// back up: the second bar comes up where the table already stands, not at its
// start, and the table does not move to meet it.
func TestTheBarComesUpWhereTheTableStands(t *testing.T) {
	b := sideScroll(t).Feed.Back
	if !b.Shown || b.Bar == nil {
		t.Fatal("back up the feed, the table with its bar below shows no second bar")
	}
	if *b.Bar != 260 || b.Box != 260 {
		t.Errorf("the table stood at 260; the bar came up at %v and the table is at %v", *b.Bar, b.Box)
	}
}

// An answer streamed in, or a font come late, widens a table that was narrow:
// its plate keeps its size and only the table grows past it. The table drawn
// again gets the second bar it now needs, with the range it now has.
func TestATableThatGrowsWideGetsItsBar(t *testing.T) {
	f := sideScroll(t).Feed
	if f.Narrow.Shown {
		t.Fatal("the table was not narrow before it grew")
	}
	g := f.Grown
	if !g.Same || g.Resized > 0.5 || g.Scrollable <= 0 {
		t.Fatalf("the fixture no longer grows the same table inside a plate of the same size: same node %v, plate moved by %.1f px, overflow %v",
			g.Same, g.Resized, g.Scrollable)
	}
	if !g.Shown {
		t.Fatal("a table that grew wider than its plate shows no second bar")
	}
	barUnder(t, "after growing", g.barSight)
}

// The dock of a brief lies over the bottom of the document, and its height
// follows its words: a narrower window wraps them onto more lines. The bar
// stands on the dock at either height, and the dock does not cover it.
func TestTheBarOfABriefStandsOnItsDock(t *testing.T) {
	got := sideScroll(t)
	for _, c := range []struct {
		name string
		at   dockSight
	}{{"a wide window", got.Brief.Wide}, {"a narrow window", got.Brief.Narrow}} {
		if !c.at.Shown {
			t.Errorf("%s: a brief with a table taller than the window shows no second bar", c.name)
			continue
		}
		if math.Abs(c.at.Bottom-c.at.Dock) > 1 {
			t.Errorf("%s: the bar ends at %.1f, the dock begins at %.1f", c.name, c.at.Bottom, c.at.Dock)
		}
		barUnder(t, c.name, c.at.barSight)
	}
	if got.Brief.Narrow.DockHeight <= got.Brief.Wide.DockHeight {
		t.Errorf("the dock is %v px high in the narrow window and %v in the wide one: the fixture no longer varies it",
			got.Brief.Narrow.DockHeight, got.Brief.Wide.DockHeight)
	}
}

// A CSV keeps its own height and its head over the rows, and in a short
// viewer its bottom bar is below what is in sight: the second bar rides the
// bottom of the viewer until the sheet's own comes up.
func TestASheetCarriesItsBarWhileItsOwnIsBelow(t *testing.T) {
	got := sideScroll(t)
	f := got.File
	if f.Scrollable <= 0 {
		t.Fatalf("the sheet of the fixture is not wider than its box (%v)", f.Scrollable)
	}
	if !f.Top.Shown {
		t.Fatal("a sheet whose bottom is below the viewer shows no second bar")
	}
	if math.Abs(f.Top.Bottom-f.Top.Edge) > 1 {
		t.Errorf("the bar ends at %.1f, not at the bottom of the viewer %.1f", f.Top.Bottom, f.Top.Edge)
	}
	barUnder(t, "in the viewer", f.Top.barSight)
	if f.End.Shown {
		t.Error("the second bar shows with the sheet's own bar in sight: two bars")
	}
}
