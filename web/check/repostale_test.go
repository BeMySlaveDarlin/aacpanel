package check

import (
	"slices"
	"strings"
	"testing"
)

func TestRepoWindowsCarryRevisionAndRefreshOnceOnStale(t *testing.T) {
	var got struct {
		EarlyAndUnchanged struct {
			EarlyFileCalls    int      `json:"earlyFileCalls"`
			EarlyChangesCalls int      `json:"earlyChangesCalls"`
			InitialFileRevs   []string `json:"initialFileRevs"`
			Changes           int      `json:"changes"`
			DiffRevs          []string `json:"diffRevs"`
			FileRevs          []string `json:"fileRevs"`
			BlameRevs         []string `json:"blameRevs"`
		} `json:"earlyAndUnchanged"`
		FirstRecovery struct {
			Changes  int      `json:"changes"`
			FileRevs []string `json:"fileRevs"`
			Text     string   `json:"text"`
		} `json:"firstRecovery"`
		SecondRecovery struct {
			Changes      int      `json:"changes"`
			FileRevs     []string `json:"fileRevs"`
			Text         string   `json:"text"`
			ReloadButton bool     `json:"reloadButton"`
		} `json:"secondRecovery"`
		SameRevAfterStale struct {
			Changes  int      `json:"changes"`
			FileRevs []string `json:"fileRevs"`
			Text     string   `json:"text"`
		} `json:"sameRevAfterStale"`
		Exhausted struct {
			Changes      int    `json:"changes"`
			FileCalls    int    `json:"fileCalls"`
			ReloadButton bool   `json:"reloadButton"`
			Notice       string `json:"notice"`
		} `json:"exhausted"`
		ChangesFailed struct {
			Changes  int      `json:"changes"`
			FileRevs []string `json:"fileRevs"`
			Text     string   `json:"text"`
		} `json:"changesFailed"`
	}
	runFixture(t, "repostale.html", &got)

	if got.EarlyAndUnchanged.EarlyFileCalls != 0 {
		t.Errorf("opened file before changes arrived made %d /api/repo/file calls, want 0", got.EarlyAndUnchanged.EarlyFileCalls)
	}
	if !slices.Equal(got.EarlyAndUnchanged.InitialFileRevs, []string{"rev1"}) {
		t.Errorf("early file revs = %v, want [rev1]", got.EarlyAndUnchanged.InitialFileRevs)
	}
	if got.EarlyAndUnchanged.Changes != 0 {
		t.Errorf("unchanged flow asked /api/repo/changes %d times, want 0", got.EarlyAndUnchanged.Changes)
	}
	if !slices.Equal(got.EarlyAndUnchanged.DiffRevs, []string{"rev1"}) ||
		!slices.Equal(got.EarlyAndUnchanged.FileRevs, []string{"rev1"}) ||
		!slices.Equal(got.EarlyAndUnchanged.BlameRevs, []string{"rev1"}) {
		t.Errorf("window revs = diff:%v file:%v blame:%v, want [rev1] each",
			got.EarlyAndUnchanged.DiffRevs, got.EarlyAndUnchanged.FileRevs, got.EarlyAndUnchanged.BlameRevs)
	}

	if got.FirstRecovery.Changes != 1 || !slices.Equal(got.FirstRecovery.FileRevs, []string{"rev1", "rev2"}) || !strings.Contains(got.FirstRecovery.Text, "fresh rev2") {
		t.Errorf("first stale recovery = %+v", got.FirstRecovery)
	}
	if got.SecondRecovery.Changes != 2 || !slices.Equal(got.SecondRecovery.FileRevs, []string{"rev3", "rev4"}) || !strings.Contains(got.SecondRecovery.Text, "fresh rev4") || got.SecondRecovery.ReloadButton {
		t.Errorf("second stale recovery = %+v", got.SecondRecovery)
	}

	if got.SameRevAfterStale.Changes != 1 || !slices.Equal(got.SameRevAfterStale.FileRevs, []string{"rev4", "rev4"}) || !strings.Contains(got.SameRevAfterStale.Text, "same rev4 fresh") {
		t.Errorf("same-rev stale recovery = %+v", got.SameRevAfterStale)
	}

	if got.Exhausted.Changes != 1 {
		t.Errorf("repeated stale refreshed /api/repo/changes %d times, want 1 automatic retry", got.Exhausted.Changes)
	}
	if got.Exhausted.FileCalls != 2 {
		t.Errorf("repeated stale requested /api/repo/file %d times, want 2", got.Exhausted.FileCalls)
	}
	if !got.Exhausted.ReloadButton {
		t.Errorf("repeated stale did not show Reload button; view text: %q", got.Exhausted.Notice)
	}

	if got.ChangesFailed.Changes < 1 || !slices.Equal(got.ChangesFailed.FileRevs, []string{""}) || !strings.Contains(got.ChangesFailed.Text, "fallback no rev") {
		t.Errorf("failed changes fallback = %+v", got.ChangesFailed)
	}
}
