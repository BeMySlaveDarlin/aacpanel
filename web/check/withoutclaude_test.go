package check

import (
	"strings"
	"testing"
)

func TestHostsWithoutClaudeUI(t *testing.T) {
	type ownRow struct {
		Agent string `json:"agent"`
		Name  string `json:"name"`
		Live  int    `json:"live"`
	}
	var got struct {
		OwnMapped   []ownRow `json:"ownMapped"`
		OwnFallback []ownRow `json:"ownFallback"`
		NewContour  []string `json:"newContour"`
		NewConfirm  bool     `json:"newContourConfirm"`
		NewSent     []struct {
			Method string         `json:"method"`
			URL    string         `json:"url"`
			Body   map[string]any `json:"body"`
		} `json:"newContourSent"`
		TransferEmptySource   string     `json:"transferEmptySource"`
		TransferBothClaude    string     `json:"transferBothClaude"`
		TransferMixedUnpicked string     `json:"transferMixedUnpicked"`
		TransferEmptyDest     string     `json:"transferEmptyDest"`
		HomeOpened            [][]string `json:"homeOpened"`
		HomeSentCount         int        `json:"homeSentCount"`
		HomeHelperLive        bool       `json:"homeHelperLive"`
		CloseCodexHome        bool       `json:"closeCodexHome"`
		CloseCodexNormal      bool       `json:"closeCodexNormal"`
		CloseAgyHome          bool       `json:"closeAgyHome"`
		CloseAgyNormal        bool       `json:"closeAgyNormal"`
		CloseAgyOutHome       bool       `json:"closeAgyOutHome"`
		CloseAgyOutNormal     bool       `json:"closeAgyOutNormal"`
		CloseDeskCodexHome    bool       `json:"closeDeskCodexHome"`
		CloseDeskCodexNormal  bool       `json:"closeDeskCodexNormal"`
		CloseDeskAgyHome      bool       `json:"closeDeskAgyHome"`
		CloseDeskAgyNormal    bool       `json:"closeDeskAgyNormal"`
		CloseDeskOutHome      bool       `json:"closeDeskOutHome"`
		CloseDeskOutNormal    bool       `json:"closeDeskOutNormal"`
	}
	runFixture(t, "withoutclaude.html", &got)

	if len(got.OwnMapped) != 2 || got.OwnMapped[0].Agent != "codex" || got.OwnMapped[0].Live != 1 ||
		got.OwnMapped[1].Agent != "agy" || got.OwnMapped[1].Live != 1 {
		t.Errorf("ownMapped = %+v", got.OwnMapped)
	}
	if len(got.OwnFallback) != 2 || got.OwnFallback[0].Name != "personal" || got.OwnFallback[0].Live != 1 ||
		got.OwnFallback[1].Name != "personal" || got.OwnFallback[1].Live != 1 {
		t.Errorf("ownFallback = %+v", got.OwnFallback)
	}
	if len(got.NewContour) != 2 || !strings.Contains(got.NewContour[0], "Codex home on this host") ||
		!strings.Contains(got.NewContour[1], "Gemini home on this host") {
		t.Errorf("newContour = %v", got.NewContour)
	}
	if !got.NewConfirm || len(got.NewSent) != 1 || got.NewSent[0].URL != "/api/profiles" ||
		got.NewSent[0].Body["name"] != "gem" || got.NewSent[0].Body["configDir"] != "" {
		t.Errorf("newContour submit: confirm=%v sent=%+v", got.NewConfirm, got.NewSent)
	}
	if !strings.Contains(got.TransferEmptySource, "existing conversations stay") {
		t.Errorf("transferEmptySource = %q", got.TransferEmptySource)
	}
	if !strings.Contains(got.TransferBothClaude, "carry this project's Claude conversations") {
		t.Errorf("transferBothClaude = %q", got.TransferBothClaude)
	}
	if !strings.Contains(got.TransferMixedUnpicked, "only when both contours have a Claude directory") {
		t.Errorf("transferMixedUnpicked = %q", got.TransferMixedUnpicked)
	}
	if !strings.Contains(got.TransferEmptyDest, "Claude history stays in beta") {
		t.Errorf("transferEmptyDest = %q", got.TransferEmptyDest)
	}
	if len(got.HomeOpened) != 1 || got.HomeOpened[0][0] != "codex-1111aaaa" || got.HomeOpened[0][1] != "cx-main" || got.HomeSentCount != 0 || got.HomeHelperLive {
		t.Errorf("home button opened=%v sent=%d helperLive=%v", got.HomeOpened, got.HomeSentCount, got.HomeHelperLive)
	}
	if got.CloseCodexHome || !got.CloseCodexNormal ||
		got.CloseAgyHome || !got.CloseAgyNormal ||
		got.CloseAgyOutHome || !got.CloseAgyOutNormal ||
		got.CloseDeskCodexHome || !got.CloseDeskCodexNormal ||
		got.CloseDeskAgyHome || !got.CloseDeskAgyNormal ||
		got.CloseDeskOutHome || !got.CloseDeskOutNormal {
		t.Errorf("close visibility: codex=(%v/%v) agy=(%v/%v) agyOut=(%v/%v) deskCodex=(%v/%v) deskAgy=(%v/%v) deskOut=(%v/%v)",
			got.CloseCodexHome, got.CloseCodexNormal, got.CloseAgyHome, got.CloseAgyNormal,
			got.CloseAgyOutHome, got.CloseAgyOutNormal, got.CloseDeskCodexHome, got.CloseDeskCodexNormal,
			got.CloseDeskAgyHome, got.CloseDeskAgyNormal, got.CloseDeskOutHome, got.CloseDeskOutNormal)
	}
}
