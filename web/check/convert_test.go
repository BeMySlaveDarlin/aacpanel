package check

import (
	"os"
	"strings"
	"testing"
)

func TestConvertButtonPickerAndDisabledReasons(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}

	type toolBtn struct {
		Target   string `json:"target"`
		Label    string `json:"label"`
		Disabled bool   `json:"disabled"`
		Title    string `json:"title"`
	}
	type toolsView struct {
		EndLabels []string  `json:"endLabels"`
		Buttons   []toolBtn `json:"buttons"`
		Note      string    `json:"note"`
		NoteWhy   bool      `json:"noteWhy"`
	}
	type confirmView struct {
		Error   string `json:"error"`
		Title   string `json:"title"`
		Choices []struct {
			Label    string `json:"label"`
			Disabled bool   `json:"disabled"`
			Checked  bool   `json:"checked"`
		} `json:"choices"`
		Reasons []string `json:"reasons"`
		Sent    *struct {
			Kind   string         `json:"kind"`
			Target string         `json:"target"`
			Params map[string]any `json:"params"`
		} `json:"sent"`
	}
	var got struct {
		ClaudeTools    toolsView   `json:"claudeTools"`
		ClaudeConfirm  confirmView `json:"claudeConfirm"`
		CodexTools     toolsView   `json:"codexTools"`
		CodexConfirm   confirmView `json:"codexConfirm"`
		AgyTools       toolsView   `json:"agyTools"`
		CardEnabled    toolsView   `json:"cardEnabled"`
		CardConfirm    confirmView `json:"cardConfirm"`
		CardDisabled   toolsView   `json:"cardDisabled"`
		HeaderDropdown struct {
			Pie           bool      `json:"pie"`
			Sections      []string  `json:"sections"`
			Tools         toolsView `json:"tools"`
			EscapeClosed  bool      `json:"escapeClosed"`
			OutsideClosed bool      `json:"outsideClosed"`
		} `json:"headerDropdown"`
		HeaderConfirm confirmView `json:"headerConfirm"`
		PieConvert    struct {
			SubKeys []string    `json:"subKeys"`
			Confirm confirmView `json:"confirm"`
		} `json:"pieConvert"`
	}
	runWideFixture(t, "convert.html", &got)

	// 1. Claude session: Convert sits next to Reset and Restart with both Codex and Gemini enabled.
	if strings.Join(got.ClaudeTools.EndLabels, ",") != "Reset context,Convert session,Restart the session" {
		t.Errorf("claude toolend labels: %v", got.ClaudeTools.EndLabels)
	}
	if len(got.ClaudeTools.Buttons) != 2 ||
		got.ClaudeTools.Buttons[0].Target != "codex" || got.ClaudeTools.Buttons[0].Disabled ||
		got.ClaudeTools.Buttons[1].Target != "agy" || got.ClaudeTools.Buttons[1].Disabled {
		t.Errorf("claude convert targets: %+v", got.ClaudeTools.Buttons)
	}
	if got.ClaudeConfirm.Error != "" || got.ClaudeConfirm.Sent == nil ||
		got.ClaudeConfirm.Sent.Kind != "session.convert" ||
		got.ClaudeConfirm.Sent.Target != "shop" ||
		got.ClaudeConfirm.Sent.Params["agent"] != "codex" {
		t.Fatalf("claude convert confirm sent %+v", got.ClaudeConfirm)
	}

	// 2. Codex session: Convert sits right after Restart; Claude enabled, Gemini disabled with contour reason.
	if strings.Join(got.CodexTools.EndLabels, ",") != "Stop the turn,Reset context,Restart the session,Convert session,Close the session" {
		t.Errorf("codex toolend labels: %v", got.CodexTools.EndLabels)
	}
	if len(got.CodexTools.Buttons) != 2 ||
		got.CodexTools.Buttons[0].Target != "claude" || got.CodexTools.Buttons[0].Disabled ||
		got.CodexTools.Buttons[1].Target != "agy" || !got.CodexTools.Buttons[1].Disabled ||
		!strings.Contains(got.CodexTools.Buttons[1].Title, "no agy account bound") {
		t.Errorf("codex convert targets: %+v", got.CodexTools.Buttons)
	}
	if !got.CodexTools.NoteWhy || !strings.Contains(got.CodexTools.Note, "no agy account bound") {
		t.Errorf("codex convert note should explain missing agy account: why=%v note=%q", got.CodexTools.NoteWhy, got.CodexTools.Note)
	}
	if got.CodexConfirm.Error != "" || got.CodexConfirm.Sent == nil ||
		got.CodexConfirm.Sent.Kind != "session.convert" ||
		got.CodexConfirm.Sent.Target != "codex-2222bbbb" ||
		got.CodexConfirm.Sent.Params["agent"] != "claude" {
		t.Fatalf("codex convert confirm sent %+v", got.CodexConfirm)
	}
	if len(got.CodexConfirm.Choices) != 2 || !got.CodexConfirm.Choices[1].Disabled ||
		!strings.Contains(strings.Join(got.CodexConfirm.Reasons, " "), "no agy account bound") {
		t.Errorf("codex convert sheet should disable Gemini with reason: choices=%+v reasons=%v", got.CodexConfirm.Choices, got.CodexConfirm.Reasons)
	}

	// 3. Gemini session: Claude not installed/served AND Codex missing home on contour.
	if strings.Join(got.AgyTools.EndLabels, ",") != "Stop the turn,Reset context,Restart the session,Convert session,Close the session" {
		t.Errorf("agy toolend labels: %v", got.AgyTools.EndLabels)
	}
	if len(got.AgyTools.Buttons) != 2 ||
		got.AgyTools.Buttons[0].Target != "claude" || !got.AgyTools.Buttons[0].Disabled ||
		!strings.Contains(got.AgyTools.Buttons[0].Title, "not installed") ||
		got.AgyTools.Buttons[1].Target != "codex" || !got.AgyTools.Buttons[1].Disabled ||
		!strings.Contains(got.AgyTools.Buttons[1].Title, "no codex account or home") {
		t.Errorf("agy convert targets: %+v", got.AgyTools.Buttons)
	}
	if !got.AgyTools.NoteWhy || !strings.Contains(got.AgyTools.Note, "not installed") || !strings.Contains(got.AgyTools.Note, "no codex account or home") {
		t.Errorf("agy convert note should explain both unavailable targets: why=%v note=%q", got.AgyTools.NoteWhy, got.AgyTools.Note)
	}

	// 4. Desktop card context menu opens the desktop session panel: lifecycle bar on top, Convert targets enabled on personal, disabled with reasons on acme.
	if strings.Join(got.CardEnabled.EndLabels, ",") != "Restart the session,Pause…,Reset context" {
		t.Errorf("desktop card lifecycle bar labels: %v", got.CardEnabled.EndLabels)
	}
	if len(got.CardEnabled.Buttons) != 2 ||
		got.CardEnabled.Buttons[0].Target != "codex" || got.CardEnabled.Buttons[0].Disabled ||
		got.CardEnabled.Buttons[1].Target != "agy" || got.CardEnabled.Buttons[1].Disabled {
		t.Errorf("desktop card convert targets: %+v", got.CardEnabled.Buttons)
	}
	if got.CardConfirm.Error != "" || got.CardConfirm.Sent == nil ||
		got.CardConfirm.Sent.Kind != "session.convert" ||
		got.CardConfirm.Sent.Target != "shop" ||
		got.CardConfirm.Sent.Params["agent"] != "codex" {
		t.Fatalf("desktop card convert confirm sent %+v", got.CardConfirm)
	}
	if !got.CardDisabled.NoteWhy ||
		!strings.Contains(got.CardDisabled.Note, "not installed") ||
		!strings.Contains(got.CardDisabled.Note, "no codex account or home") {
		t.Errorf("desktop card disabled convert note: %+v", got.CardDisabled)
	}

	// 5. Desktop header dropdown opens the two-column desktop session panel (not a pie), closes on Escape and outside click, and converts.
	hd := got.HeaderDropdown
	if hd.Pie {
		t.Error("desktop session button still opened a radial pie instead of the desktop session panel")
	}
	if strings.Join(hd.Sections, ",") != "Engine & host,Session & map" {
		t.Errorf("desktop header dropdown sections: %v", hd.Sections)
	}
	if strings.Join(hd.Tools.EndLabels, ",") != "Restart the session,Pause…,Reset context" {
		t.Errorf("desktop header dropdown lifecycle bar labels: %v", hd.Tools.EndLabels)
	}
	if len(hd.Tools.Buttons) != 2 ||
		hd.Tools.Buttons[0].Target != "codex" || hd.Tools.Buttons[0].Disabled ||
		hd.Tools.Buttons[1].Target != "agy" || hd.Tools.Buttons[1].Disabled {
		t.Errorf("desktop header dropdown convert targets: %+v", hd.Tools.Buttons)
	}
	if !hd.EscapeClosed || !hd.OutsideClosed {
		t.Errorf("desktop header dropdown close: escape=%v outside=%v", hd.EscapeClosed, hd.OutsideClosed)
	}
	if got.HeaderConfirm.Error != "" || got.HeaderConfirm.Sent == nil ||
		got.HeaderConfirm.Sent.Kind != "session.convert" ||
		got.HeaderConfirm.Sent.Target != "shop" ||
		got.HeaderConfirm.Sent.Params["agent"] != "codex" {
		t.Fatalf("desktop header convert confirm sent %+v", got.HeaderConfirm)
	}

	// 6. Radial Pie with sibling sub-rings (more before convert): Convert opens its own targets and sends session.convert.
	if strings.Join(got.PieConvert.SubKeys, ",") != "convert-codex,convert-agy" {
		t.Fatalf("pie Convert opened sub-ring %v, expected [convert-codex convert-agy]", got.PieConvert.SubKeys)
	}
	if got.PieConvert.Confirm.Error != "" || got.PieConvert.Confirm.Sent == nil ||
		got.PieConvert.Confirm.Sent.Kind != "session.convert" ||
		got.PieConvert.Confirm.Sent.Target != "shop" ||
		got.PieConvert.Confirm.Sent.Params["agent"] != "codex" {
		t.Fatalf("pie convert confirm sent %+v", got.PieConvert.Confirm)
	}
}
