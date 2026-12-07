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
	type menuItem struct {
		Label    string `json:"label"`
		Disabled bool   `json:"disabled"`
		Note     string `json:"note"`
		Tip      string `json:"tip"`
	}
	var got struct {
		ClaudeTools   toolsView   `json:"claudeTools"`
		ClaudeConfirm confirmView `json:"claudeConfirm"`
		CodexTools    toolsView   `json:"codexTools"`
		CodexConfirm  confirmView `json:"codexConfirm"`
		AgyTools      toolsView   `json:"agyTools"`
		MenuEnabled   []menuItem  `json:"menuEnabled"`
		MenuDisabled  []menuItem  `json:"menuDisabled"`
	}
	runFixture(t, "convert.html", &got)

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

	// 4. Desktop menu: Convert item sits right after Restart, enabled on personal and disabled with reasons on acme.
	findMenu := func(items []menuItem, label string) (int, menuItem) {
		for i, it := range items {
			if it.Label == label {
				return i, it
			}
		}
		return -1, menuItem{}
	}
	rIdx, _ := findMenu(got.MenuEnabled, "Restart the session")
	cIdx, cItem := findMenu(got.MenuEnabled, "Convert session…")
	if rIdx < 0 || cIdx != rIdx+1 || cItem.Disabled {
		t.Errorf("enabled menu convert item: restart=%d convert=%d item=%+v", rIdx, cIdx, cItem)
	}
	drIdx, _ := findMenu(got.MenuDisabled, "Restart the session")
	dcIdx, dcItem := findMenu(got.MenuDisabled, "Convert session…")
	if drIdx < 0 || dcIdx != drIdx+1 || !dcItem.Disabled ||
		!strings.Contains(dcItem.Tip+dcItem.Note, "not installed") ||
		!strings.Contains(dcItem.Tip+dcItem.Note, "no codex account or home") {
		t.Errorf("disabled menu convert item: restart=%d convert=%d item=%+v", drIdx, dcIdx, dcItem)
	}
}
