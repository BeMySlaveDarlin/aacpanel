package check

import (
	"reflect"
	"strings"
	"testing"
)

// A Gemini conversation shows its checklist above the composer when live and
// above the resume bar when closed, opens the full checklist sheet on tap,
// draws exit_plan_mode plans as PlanCard with in-place /api/chat/text expansion
// when cut, and attaches generate_image outputs on tool calls and CallView.
func TestGeminiChecklistPlanCardAndGeneratedImage(t *testing.T) {
	parallel(t)
	var got struct {
		Error    string `json:"error"`
		LiveLine struct {
			Num   string   `json:"num"`
			Step  string   `json:"step"`
			Ticks []string `json:"ticks"`
		} `json:"liveLine"`
		LiveSheet struct {
			Head  string `json:"head"`
			Sub   string `json:"sub"`
			Items []struct {
				Cls    string `json:"cls"`
				Text   string `json:"text"`
				Struck bool   `json:"struck"`
			} `json:"items"`
		} `json:"liveSheet"`
		ShortPlan struct {
			Tag      string   `json:"tag"`
			Headings int      `json:"headings"`
			Items    int      `json:"items"`
			Codes    []string `json:"codes"`
			Button   string   `json:"button"`
			Warn     string   `json:"warn"`
		} `json:"shortPlan"`
		CutPlanBefore struct {
			Tag    string `json:"tag"`
			Button string `json:"button"`
			Warn   string `json:"warn"`
		} `json:"cutPlanBefore"`
		CutPlanAfter struct {
			Text   string   `json:"text"`
			Button string   `json:"button"`
			Warn   string   `json:"warn"`
			Items  int      `json:"items"`
			Codes  []string `json:"codes"`
		} `json:"cutPlanAfter"`
		ImageCall struct {
			Name        string `json:"name"`
			Arg         string `json:"arg"`
			ThumbLoaded bool   `json:"thumbLoaded"`
		} `json:"imageCall"`
		ImageCallView struct {
			ShotLoaded bool `json:"shotLoaded"`
			Count      int  `json:"count"`
		} `json:"imageCallView"`
		SubImageCall struct {
			Name        string `json:"name"`
			Arg         string `json:"arg"`
			ThumbLoaded bool   `json:"thumbLoaded"`
		} `json:"subImageCall"`
		ClosedLine struct {
			BeforeResume bool   `json:"beforeResume"`
			Num          string `json:"num"`
			Step         string `json:"step"`
		} `json:"closedLine"`
		ClosedSheetItems []string            `json:"closedSheetItems"`
		ChatRequests     []map[string]string `json:"chatRequests"`
		TextRequests     []map[string]string `json:"textRequests"`
		ImageRequests    []map[string]string `json:"imageRequests"`
	}
	runFixture(t, "agyfeed.html", &got)
	if got.Error != "" {
		t.Fatalf("fixture failed: %s", got.Error)
	}

	if got.LiveLine.Num != "3/4" || got.LiveLine.Step != "Implement plan card" || len(got.LiveLine.Ticks) != 4 {
		t.Errorf("live checklist line read %+v", got.LiveLine)
	}
	if got.LiveSheet.Head != "checklist" || !strings.Contains(got.LiveSheet.Sub, "1 done") || !strings.Contains(got.LiveSheet.Sub, "1 dropped") {
		t.Errorf("live checklist sheet head read %+v", got.LiveSheet)
	}
	if len(got.LiveSheet.Items) != 4 || !got.LiveSheet.Items[1].Struck || got.LiveSheet.Items[1].Text != "Skip legacy fallback" {
		t.Errorf("live checklist sheet items read %+v", got.LiveSheet.Items)
	}

	if got.ShortPlan.Tag != "plan" || got.ShortPlan.Headings < 1 || got.ShortPlan.Items != 2 ||
		!contains("update_steps", got.ShortPlan.Codes) || got.ShortPlan.Button != "" || got.ShortPlan.Warn != "" {
		t.Errorf("short plan card read %+v", got.ShortPlan)
	}
	if got.CutPlanBefore.Tag != "plan" || got.CutPlanBefore.Button != "Show the whole plan" ||
		!strings.Contains(got.CutPlanBefore.Warn, "longer than shown") {
		t.Errorf("cut plan card before expand read %+v", got.CutPlanBefore)
	}
	if !strings.Contains(got.CutPlanAfter.Text, "Tail step reached.") || got.CutPlanAfter.Button != "" ||
		got.CutPlanAfter.Warn != "" || got.CutPlanAfter.Items != 2 || !contains("role=plan", got.CutPlanAfter.Codes) {
		t.Errorf("cut plan card after expand read %+v", got.CutPlanAfter)
	}
	if len(got.TextRequests) != 1 || got.TextRequests[0]["role"] != "plan" || got.TextRequests[0]["pos"] != "20" {
		t.Errorf("plan expansion requests = %+v", got.TextRequests)
	}

	if got.ImageCall.Name != "generate_image" || got.ImageCall.Arg != "hero_card" || !got.ImageCall.ThumbLoaded {
		t.Errorf("generate_image call row read %+v", got.ImageCall)
	}
	if !got.ImageCallView.ShotLoaded || got.ImageCallView.Count != 1 {
		t.Errorf("generate_image CallView read %+v", got.ImageCallView)
	}
	if len(got.ImageRequests) == 0 || got.ImageRequests[0]["pos"] != "30" ||
		got.ImageRequests[0]["i"] != "0" || got.ImageRequests[0]["part"] != "0" {
		t.Errorf("generate_image image requests = %+v", got.ImageRequests)
	}

	if got.SubImageCall.Name != "generate_image" || got.SubImageCall.Arg != "sub_banner" || !got.SubImageCall.ThumbLoaded {
		t.Errorf("subagent generate_image call row read %+v", got.SubImageCall)
	}
	var subFeedReq, subImgReq map[string]string
	for _, r := range got.ChatRequests {
		if r["id"] == "33333333-4444-4555-8666-777777777777" {
			subFeedReq = r
		}
	}
	for _, r := range got.ImageRequests {
		if r["id"] == "33333333-4444-4555-8666-777777777777" {
			subImgReq = r
		}
	}
	const wantParent = "11111111-2222-4333-8444-555555555555"
	if subFeedReq == nil || subFeedReq["parent"] != wantParent {
		t.Errorf("subagent feed request = %+v, want parent=%s", subFeedReq, wantParent)
	}
	if subImgReq == nil || subImgReq["parent"] != wantParent || subImgReq["pos"] != "50" || subImgReq["part"] != "0" {
		t.Errorf("subagent image request = %+v, want parent=%s pos=50 part=0", subImgReq, wantParent)
	}

	if !got.ClosedLine.BeforeResume || got.ClosedLine.Num != "3/3" || got.ClosedLine.Step != "Final review" {
		t.Errorf("closed Gemini checklist bar read %+v", got.ClosedLine)
	}
	wantClosed := []string{"Draft schema", "Ship endpoints", "Final review"}
	if !reflect.DeepEqual(got.ClosedSheetItems, wantClosed) {
		t.Errorf("closed checklist sheet items = %v, want %v", got.ClosedSheetItems, wantClosed)
	}
}
