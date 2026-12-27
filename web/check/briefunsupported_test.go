package check

import (
	"reflect"
	"strings"
	"testing"
)

func TestUnsupportedBriefLeavesTheShelfUsable(t *testing.T) {
	var got struct {
		Titles        []string `json:"titles"`
		Raw           string   `json:"raw"`
		Fields        int      `json:"fields"`
		Refusal       string   `json:"refusal"`
		BeforeConfirm int      `json:"beforeConfirm"`
		LegacyAsks    string   `json:"legacyAsks"`
		Removed       []string `json:"removed"`
		Returned      bool     `json:"returned"`
	}
	runFixture(t, "briefunsupported.html", &got)
	if !reflect.DeepEqual(got.Titles, []string{"Legacy", "Current brief"}) {
		t.Fatalf("the mixed shelf lost its cards: %v", got.Titles)
	}
	if !strings.Contains(got.Raw, "format is not supported") || !strings.Contains(got.Refusal, "format is not supported") || got.Fields != 0 {
		t.Errorf("the question document did not explain its format: %+v", got)
	}
	if got.BeforeConfirm != 0 || got.LegacyAsks != "remove?" || !got.Returned ||
		!reflect.DeepEqual(got.Removed, []string{"POST /api/briefs/modern/dismiss", "DELETE /api/briefs/legacy"}) {
		t.Errorf("removal or returning to the shelf failed: %+v", got)
	}
}
