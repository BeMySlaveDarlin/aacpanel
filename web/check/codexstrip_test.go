package check

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// codexBand is the band under the field of a codex thread, as a fixture
// reads it.
type codexBand struct {
	Think    string   `json:"think"`
	Perm     string   `json:"perm"`
	PermOff  *bool    `json:"permOff"`
	PermWhy  string   `json:"permWhy"`
	ThinkOff *bool    `json:"thinkOff"`
	Clip     bool     `json:"clip"`
	Claude   []string `json:"claude"`
}

// On a phone the band of a codex thread says how it thinks (model and effort)
// and what it may do across the unified four-stop permissions scale (Plan,
// Ask, Accept edits, Auto), beside the paperclip and with nothing of claude's.
// Custom and unknown permissions stand still and say why. Behind the words are
// the sheets: models and efforts (with no duplicate plan switch and no
// ultracode), and the four modes with the sandbox.
func TestTheBandOfACodexThreadSaysHowItThinksAndWhatItMayDo(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	type row struct {
		Name string `json:"name"`
		On   bool   `json:"on"`
		Off  bool   `json:"off"`
	}
	type thinkSheet struct {
		Title         string   `json:"title"`
		HasPlanSwitch bool     `json:"hasPlanSwitch"`
		Models        []row    `json:"models"`
		Effort        string   `json:"effort"`
		Stops         []string `json:"stops"`
		StopOn        string   `json:"stopOn"`
		Ultra         bool     `json:"ultra"`
	}
	var got struct {
		Ask, Plan, AcceptEdits, Auto, Custom, Unknown codexBand
		AskedBeforeOpen                               int              `json:"askedBeforeOpen"`
		Think                                         thinkSheet       `json:"think"`
		AfterModel                                    thinkSheet       `json:"afterModel"`
		ModelSent                                     []map[string]any `json:"modelSent"`
		EffortSent                                    []map[string]any `json:"effortSent"`
		ChipAfter                                     string           `json:"chipAfter"`
		Perm                                          struct {
			Title   string   `json:"title"`
			Rows    []row    `json:"rows"`
			Sandbox []string `json:"sandbox"`
		} `json:"perm"`
		PlanModeSent []map[string]any `json:"planModeSent"`
		ModeSent     []map[string]any `json:"modeSent"`
		PermAfter    string           `json:"permAfter"`
		Targets      []string         `json:"targets"`
		CustomOpened bool             `json:"customOpened"`
	}
	runFixture(t, "codexstrip.html", &got)

	pressable := func(where string, b codexBand, think, perm string) {
		t.Helper()
		if b.Think != think || b.Perm != perm {
			t.Errorf("%s: the band says %q and %q, expected %q and %q", where, b.Think, b.Perm, think, perm)
		}
		if b.ThinkOff == nil || *b.ThinkOff || b.PermOff == nil || *b.PermOff {
			t.Errorf("%s: the words of the band are off (%v, %v)", where, b.ThinkOff, b.PermOff)
		}
		if !b.Clip || len(b.Claude) != 0 {
			t.Errorf("%s: the band has the paperclip %v and claude's words %v", where, b.Clip, b.Claude)
		}
	}
	pressable("ask", got.Ask, "gpt-6-astra · High", "Ask")
	pressable("plan", got.Plan, "gpt-6-astra · High", "Plan")
	pressable("accept edits", got.AcceptEdits, "gpt-6-astra · High", "Edits")
	pressable("auto", got.Auto, "gpt-6-astra · High", "Auto")

	still := func(where string, b codexBand, word, why string) {
		t.Helper()
		if b.Perm != word || b.PermOff == nil || !*b.PermOff || !strings.Contains(b.PermWhy, why) {
			t.Errorf("%s: what codex may do reads %q (off %v, %q), expected %q standing still and saying %q",
				where, b.Perm, b.PermOff, b.PermWhy, word, why)
		}
		if b.Think != "gpt-6-astra · High" || b.ThinkOff == nil || *b.ThinkOff {
			t.Errorf("%s: how codex thinks reads %q (off %v), expected the model and the effort, pressable", where, b.Think, b.ThinkOff)
		}
	}
	still("settings of its own", got.Custom, "Custom", "permissions of its own")
	still("a thread the panel only reads", got.Unknown, "Unknown", "the panel only reads this thread")
	if got.CustomOpened {
		t.Error("the word of settings of the thread's own opens a list to pick from")
	}
	if got.AskedBeforeOpen != 0 {
		t.Errorf("the catalogue of codex was asked %d times before a list was opened", got.AskedBeforeOpen)
	}

	if got.Think.Title != "How codex thinks" || got.Think.HasPlanSwitch {
		t.Errorf("the sheet of how codex thinks is %q with plan switch %v", got.Think.Title, got.Think.HasPlanSwitch)
	}
	wantModels := []row{{Name: "gpt-6-astra", On: true}, {Name: "gpt-6-astra-mini"}}
	if !reflect.DeepEqual(got.Think.Models, wantModels) {
		t.Errorf("the sheet lists the models %+v, expected the catalogue with the thread's own picked", got.Think.Models)
	}
	if strings.Join(got.Think.Stops, ",") != "Low,Medium,High,Extra" || got.Think.StopOn != "High" || got.Think.Ultra {
		t.Errorf("the scale has %v at %q (ultracode %v), expected the efforts the model takes at High and no ultracode",
			got.Think.Stops, got.Think.StopOn, got.Think.Ultra)
	}
	one := func(what string, sent []map[string]any, want map[string]any) {
		t.Helper()
		if len(sent) != 1 || !reflect.DeepEqual(sent[0], want) {
			t.Errorf("%s sent %v, expected one setting %v", what, sent, want)
		}
	}
	one("the press on a model", got.ModelSent, map[string]any{"model": "gpt-6-astra-mini"})
	if strings.Join(got.AfterModel.Stops, ",") != "Minimal,Low,Medium" || got.AfterModel.StopOn != "Medium" ||
		got.AfterModel.Effort != "Effort · Medium" {
		t.Errorf("after the model the sheet shows %+v, expected its efforts at its own default, since it does not take High", got.AfterModel)
	}
	one("the press on an effort", got.EffortSent, map[string]any{"effort": "minimal"})
	if got.ChipAfter != "gpt-6-astra-mini · Minimal" {
		t.Errorf("after the picks the band says %q", got.ChipAfter)
	}

	if got.Perm.Title != "What codex may do" {
		t.Errorf("the sheet of the modes is titled %q", got.Perm.Title)
	}
	wantModes := []row{{Name: "Plan"}, {Name: "Ask", On: true}, {Name: "Accept edits"}, {Name: "Auto"}}
	if !reflect.DeepEqual(got.Perm.Rows, wantModes) {
		t.Errorf("the sheet offers the modes %+v, expected the four unified modes with Ask picked", got.Perm.Rows)
	}
	if strings.Join(got.Perm.Sandbox, "|") != "writes nothing|beyond it codex asks you|full access only when a thread starts" {
		t.Errorf("the sandbox of the thread reads %v", got.Perm.Sandbox)
	}
	one("the press on Plan", got.PlanModeSent, map[string]any{"mode": "plan"})
	one("the press on Auto", got.ModeSent, map[string]any{"mode": "auto"})
	if got.PermAfter != "Auto" {
		t.Errorf("after the pick the band says %q", got.PermAfter)
	}
	if strings.Join(got.Targets, ",") != "codex-5afc361b" {
		t.Errorf("the settings went to %v", got.Targets)
	}
}
