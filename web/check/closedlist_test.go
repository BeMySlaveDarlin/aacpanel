package check

import (
	"fmt"
	"slices"
	"testing"
)

type closedListCard struct {
	Name   string `json:"name"`
	Closed bool   `json:"closed"`
	Kid    bool   `json:"kid"`
	Depth  int    `json:"depth"`
}

type closedListCase struct {
	Total       int                       `json:"total"`
	LiveNames   []string                  `json:"liveNames"`
	ClosedNames []string                  `json:"closedNames"`
	Names       []string                  `json:"names"`
	ByName      map[string]closedListCard `json:"byName"`
	Stubs       []string                  `json:"stubs"`
	Opened      []struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
	} `json:"openedClosedParent"`
}

// Verifies the closed-session list rules across phone and desktop viewports:
// live uncapped, closed filling up to N newest-first, 5-minute window past N,
// parent-child hierarchy placement, and the Show closed sessions toggle.
func TestClosedList(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name string
		run  func(*testing.T, string, any)
	}{
		{"phone", runFixture},
		{"desk", runWideFixture},
	} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				Wide         bool           `json:"wide"`
				Cap30        closedListCase `json:"cap30"`
				Window5m     closedListCase `json:"window5m"`
				HierarchyOn  closedListCase `json:"hierarchyOn"`
				HierarchyOff closedListCase `json:"hierarchyOff"`
				Cap10        closedListCase `json:"cap10"`
			}
			screen.run(t, "closedlist.html", &got)
			if got.Wide != (screen.name == "desk") {
				t.Fatalf("ran %s viewport with wide=%v", screen.name, got.Wide)
			}

			// 1. 3 live + 40 unsorted closed -> 30 total (3 live + 27 freshest).
			if got.Cap30.Total != 30 || len(got.Cap30.LiveNames) != 3 || len(got.Cap30.ClosedNames) != 27 {
				t.Fatalf("cap30: got total=%d live=%d closed=%d, want 30/3/27",
					got.Cap30.Total, len(got.Cap30.LiveNames), len(got.Cap30.ClosedNames))
			}
			for m := 10; m <= 36; m++ {
				want := fmt.Sprintf("closed-%dm", m)
				if !slices.Contains(got.Cap30.ClosedNames, want) {
					t.Errorf("cap30: missing fresher closed card %q in %v", want, got.Cap30.ClosedNames)
				}
			}
			for m := 37; m <= 49; m++ {
				unwant := fmt.Sprintf("closed-%dm", m)
				if slices.Contains(got.Cap30.ClosedNames, unwant) {
					t.Errorf("cap30: older closed card %q should be excluded", unwant)
				}
			}

			// 2. 35 live + 2m closed + 10m closed -> 36 total (2m visible, 10m hidden).
			if got.Window5m.Total != 36 || len(got.Window5m.LiveNames) != 35 ||
				!slices.Equal(got.Window5m.ClosedNames, []string{"closed-2m"}) {
				t.Errorf("window5m: got total=%d live=%d closed=%v, want 36/35/[closed-2m]",
					got.Window5m.Total, len(got.Window5m.LiveNames), got.Window5m.ClosedNames)
			}

			// 3. Hierarchy with showClosed=true.
			hon := got.HierarchyOn
			if len(hon.Stubs) != 0 {
				t.Errorf("hierarchyOn: unexpected ParentStub %v when closed parent is available", hon.Stubs)
			}
			checkCard := func(name string, wantClosed, wantKid bool, wantDepth int) {
				c, ok := hon.ByName[name]
				if !ok {
					t.Errorf("hierarchyOn: missing card %q in %v", name, hon.Names)
					return
				}
				if c.Closed != wantClosed || c.Kid != wantKid || c.Depth != wantDepth {
					t.Errorf("hierarchyOn: card %q = %+v, want closed=%v kid=%v depth=%d",
						name, c, wantClosed, wantKid, wantDepth)
				}
			}
			checkCard("live-parent", false, false, 0)
			checkCard("closed-kid", true, true, 1)
			checkCard("closed-parent", true, false, 0)
			checkCard("orphan-live", false, true, 1)
			checkCard("closed-grandparent", true, false, 0)
			checkCard("closed-grandkid", true, true, 1)

			assertChildAfterParent := func(parent, child string) {
				pi := slices.Index(hon.Names, parent)
				ci := slices.Index(hon.Names, child)
				if pi < 0 || ci != pi+1 {
					t.Errorf("hierarchyOn: expected %q directly under %q, order=%v", child, parent, hon.Names)
				}
			}
			assertChildAfterParent("live-parent", "closed-kid")
			assertChildAfterParent("closed-parent", "orphan-live")
			assertChildAfterParent("closed-grandparent", "closed-grandkid")

			if len(hon.Opened) != 1 || hon.Opened[0].Name != "closed-parent" || hon.Opened[0].ID != "arch-closed-parent" ||
				(screen.name == "desk" && !hon.Opened[0].Archived) {
				t.Errorf("hierarchyOn: clicking closed parent opened %+v", hon.Opened)
			}

			// 4. showClosed=false -> 0 closed cards, ParentStub returns for closed parent.
			hoff := got.HierarchyOff
			if len(hoff.ClosedNames) != 0 || len(hoff.LiveNames) != 2 {
				t.Errorf("hierarchyOff: got live=%v closed=%v, want 2 live and 0 closed",
					hoff.LiveNames, hoff.ClosedNames)
			}
			if len(hoff.Stubs) != 1 || !slices.Contains(hoff.Names, "orphan-live") {
				t.Errorf("hierarchyOff: expected 1 ParentStub for orphan-live, stubs=%v names=%v",
					hoff.Stubs, hoff.Names)
			}

			// 5. listCards=10 -> 10 total (3 live + 7 freshest closed).
			if got.Cap10.Total != 10 || len(got.Cap10.LiveNames) != 3 || len(got.Cap10.ClosedNames) != 7 {
				t.Fatalf("cap10: got total=%d live=%d closed=%d, want 10/3/7",
					got.Cap10.Total, len(got.Cap10.LiveNames), len(got.Cap10.ClosedNames))
			}
			for m := 10; m <= 16; m++ {
				want := fmt.Sprintf("closed-%dm", m)
				if !slices.Contains(got.Cap10.ClosedNames, want) {
					t.Errorf("cap10: missing fresher closed card %q in %v", want, got.Cap10.ClosedNames)
				}
			}
			for m := 17; m <= 49; m++ {
				unwant := fmt.Sprintf("closed-%dm", m)
				if slices.Contains(got.Cap10.ClosedNames, unwant) {
					t.Errorf("cap10: older closed card %q should be excluded", unwant)
				}
			}
		})
	}
}
