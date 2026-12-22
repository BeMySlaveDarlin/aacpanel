package check

import (
	"strconv"
	"strings"
	"testing"
)

type workListRow struct {
	Title        string `json:"title"`
	Live         bool   `json:"live"`
	Gone         bool   `json:"gone"`
	Height       int    `json:"height"`
	TitleLines   int    `json:"titleLines"`
	StateLines   int    `json:"stateLines"`
	ScrollHeight int    `json:"scrollHeight"`
	ClientHeight int    `json:"clientHeight"`
	Overflows    bool   `json:"overflows"`
	Opacity      string `json:"opacity"`
	IconColor    string `json:"iconColor"`
}

type workListShot struct {
	Wide       bool          `json:"wide"`
	Rows       []workListRow `json:"rows"`
	TaskDetail struct {
		Head   string `json:"head"`
		Sub    string `json:"sub"`
		Output string `json:"output"`
	} `json:"taskDetail"`
	ObserverDetail struct {
		Head    string `json:"head"`
		Sub     string `json:"sub"`
		Command string `json:"command"`
		Log     string `json:"log"`
	} `json:"observerDetail"`
}

// Every row of the background work sheet — commands, observers and alarms —
// keeps the same two-line height with single-line ellipsis titles; live items
// stand out as full rows while finished ones recede, and tapping opens the
// full command text and logs.
func TestBackgroundWorkListHasUniformRowsAndLiveEmphasis(t *testing.T) {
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
			var got workListShot
			screen.run(t, "worklist.html", &got)

			if len(got.Rows) != 8 {
				t.Fatalf("work rows = %d, want 8: %+v", len(got.Rows), got.Rows)
			}

			minH, maxH := got.Rows[0].Height, got.Rows[0].Height
			for i, r := range got.Rows {
				if r.Height <= 0 {
					t.Fatalf("row %d has zero height: %+v", i, r)
				}
				if r.Height < minH {
					minH = r.Height
				}
				if r.Height > maxH {
					maxH = r.Height
				}
				if r.TitleLines != 1 || r.StateLines != 1 || r.ScrollHeight > r.ClientHeight {
					t.Errorf("row %d wrapped onto multiple lines: titleLines=%d stateLines=%d sh=%d ch=%d (%+v)",
						i, r.TitleLines, r.StateLines, r.ScrollHeight, r.ClientHeight, r)
				}
			}
			if maxH-minH > 1 {
				t.Errorf("row heights differ across tasks, observers and alarms: min=%d max=%d rows=%+v",
					minH, maxH, got.Rows)
			}

			// Long command keeps a single line box with ellipsis overflow on phone.
			longCmd := got.Rows[0]
			if !longCmd.Live || longCmd.Gone {
				t.Errorf("live background command missing live state: %+v", longCmd)
			}
			if !got.Wide && !longCmd.Overflows {
				t.Errorf("long command did not ellipsize on 390px phone: %+v", longCmd)
			}

			// Whatever still runs stands on top, whatever its group; what is
			// over follows in the order it came: the finished command, then
			// the finished observer.
			for i, r := range got.Rows {
				if wantLive := i < 6; r.Live != wantLive || r.Gone == wantLive {
					t.Errorf("row %d %q: live=%v gone=%v, want the six live rows first, then the two finished",
						i, r.Title, r.Live, r.Gone)
				}
			}
			doneCmd, doneObs := got.Rows[6], got.Rows[7]
			if doneCmd.Title != "git status --short" || !strings.HasPrefix(doneObs.Title, "old-deploy") {
				t.Errorf("the finished rows read %q and %q, want the finished command, then the finished observer",
					doneCmd.Title, doneObs.Title)
			}
			if longCmd.IconColor == doneCmd.IconColor {
				t.Errorf("live command icon color %q equals finished icon color %q", longCmd.IconColor, doneCmd.IconColor)
			}
			op, err := strconv.ParseFloat(doneCmd.Opacity, 64)
			if err != nil || op >= 1 {
				t.Errorf("finished command opacity = %q, want dimmed (< 1)", doneCmd.Opacity)
			}

			// Tapping opens full unwrapped command details.
			if got.TaskDetail.Head != "Background command" || !strings.Contains(got.TaskDetail.Sub, "finished-all-checks") ||
				!strings.Contains(got.TaskDetail.Output, "finished-all-checks") {
				t.Errorf("opened task card lost full command or output: %+v", got.TaskDetail)
			}
			if got.ObserverDetail.Head != "Observer" || got.ObserverDetail.Sub != "ci-watch" ||
				!strings.Contains(got.ObserverDetail.Command, "gh run watch 4242 --interval 30 --exit-status") ||
				!strings.Contains(got.ObserverDetail.Log, "run 4242") {
				t.Errorf("opened observer card lost command or log: %+v", got.ObserverDetail)
			}
		})
	}
}
