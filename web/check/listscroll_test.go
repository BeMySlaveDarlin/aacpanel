package check

import (
	"os"
	"testing"
)

// A conversation opened from the phone's list and closed again brings the
// list back where it was left, not to its top: the card pressed stands where
// it stood, the compact toolbar present as it was. On a pager of
// contours the list scrolls in its page, with a single contour in the body;
// both keep their place.
func TestThePhoneListKeepsItsPlaceAcrossAConversation(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	type place struct {
		Scroller  string `json:"scroller"`
		ScrollTop int    `json:"scrollTop"`
		Card      int    `json:"card"`
		Toolbar   bool   `json:"toolbar"`
		Tucked    bool   `json:"tucked"`
	}
	type trip struct {
		Label    string `json:"label"`
		Left     place  `json:"left"`
		Opened   bool   `json:"opened"`
		Returned bool   `json:"returned"`
		Settled  bool   `json:"settled"`
		Back     place  `json:"back"`
	}
	var got struct {
		Pager    trip     `json:"pager"`
		Body     trip     `json:"body"`
		Switched switched `json:"switched"`
	}
	runFixture(t, "listscroll.html", &got)
	got.Switched.check(t)
	for name, r := range map[string]trip{"pager": got.Pager, "body": got.Body} {
		if !r.Opened || !r.Returned || !r.Settled {
			t.Fatalf("%s: the conversation opened %v, the list came back %v, the history let go of the conversation %v",
				name, r.Opened, r.Returned, r.Settled)
		}
		if r.Left.ScrollTop < 300 || !r.Left.Toolbar || !r.Left.Tucked {
			t.Fatalf("%s: the list was not scrolled past its limits before the conversation: %+v", name, r.Left)
		}
		if r.Back.Scroller != r.Left.Scroller {
			t.Errorf("%s: the list scrolled in %q and came back in %q", name, r.Left.Scroller, r.Back.Scroller)
		}
		if r.Back.ScrollTop != r.Left.ScrollTop || r.Back.Card != r.Left.Card || r.Back.Toolbar != r.Left.Toolbar || r.Back.Tucked != r.Left.Tucked {
			t.Errorf("%s: %s stood %d px down the list scrolled to %d, and came back to %+v", name, r.Label, r.Left.Card, r.Left.ScrollTop, r.Back)
		}
	}
}

// switched is where the lists of two contours stood as they were switched:
// the first left at its end, the second fresh and then scrolled a little,
// each looked at again after the other, and the first in a list drawn anew.
type switched struct {
	First      int `json:"first"`
	Fresh      int `json:"fresh"`
	Second     int `json:"second"`
	FirstBack  int `json:"firstBack"`
	SecondBack int `json:"secondBack"`
	Anew       int `json:"anew"`
}

func (s switched) check(t *testing.T) {
	t.Helper()
	if s.First < 500 || s.Second != 150 {
		t.Fatalf("the lists were not scrolled before the switch: %+v", s)
	}
	if s.Fresh != 0 {
		t.Errorf("a contour looked at for the first time stood %d px down, expected its top", s.Fresh)
	}
	if s.FirstBack != s.First || s.SecondBack != s.Second || s.Anew != s.First {
		t.Errorf("the lists lost their places between the contours: %+v", s)
	}
}

// A switch of the contour at a desk swaps the list in one column, and each
// contour still comes back where it was left, closed conversations and all.
func TestTheDeskColumnKeepsThePlaceOfEachContour(t *testing.T) {
	var got struct {
		Switched switched `json:"switched"`
	}
	runWideFixture(t, "listscroll.html", &got)
	got.Switched.check(t)
}
