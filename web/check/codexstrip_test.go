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
	type actionSent struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	}
	type agyThink struct {
		Models        []row    `json:"models"`
		Stops         []string `json:"stops"`
		StopOn        string   `json:"stopOn"`
		Ultra         bool     `json:"ultra"`
		HasEffortHead bool     `json:"hasEffortHead"`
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
		Agy          struct {
			AskedModelsBefore         int              `json:"askedModelsBefore"`
			Band                      []string         `json:"band"`
			InitialThink              string           `json:"initialThink"`
			InitialPerm               string           `json:"initialPerm"`
			Mind                      string           `json:"mind"`
			MindInFeed                bool             `json:"mindInFeed"`
			Note                      string           `json:"note"`
			Checklist                 string           `json:"checklist"`
			RailLabels                []string         `json:"railLabels"`
			ThinkInitial              agyThink         `json:"thinkInitial"`
			EffortSent                []map[string]any `json:"effortSent"`
			OrchSent                  []map[string]any `json:"orchSent"`
			ThinkOrch                 agyThink         `json:"thinkOrch"`
			ChipOrch                  string           `json:"chipOrch"`
			ThinkBack                 agyThink         `json:"thinkBack"`
			Modes                     []row            `json:"modes"`
			ModeSent                  []map[string]any `json:"modeSent"`
			PermAfter                 string           `json:"permAfter"`
			Commands                  []string         `json:"commands"`
			InsertedGoal              string           `json:"insertedGoal"`
			SlashHints                []string         `json:"slashHints"`
			BangLabel                 string           `json:"bangLabel"`
			CompactSent               *actionSent      `json:"compactSent"`
			PermitTool                string           `json:"permitTool"`
			PermitAction              string           `json:"permitAction"`
			PermitOptions             []string         `json:"permitOptions"`
			PermitSent                *actionSent      `json:"permitSent"`
			AskSent                   *actionSent      `json:"askSent"`
			QueueButtons              []string         `json:"queueButtons"`
			UnqueueSent               *actionSent      `json:"unqueueSent"`
			ToolLabels                []string         `json:"toolLabels"`
			ToolMoveText              string           `json:"toolMoveText"`
			ToolResumeNote            string           `json:"toolResumeNote"`
			McpHasDiscover            bool             `json:"mcpHasDiscover"`
			McpButtons                []string         `json:"mcpButtons"`
			McpSent                   *actionSent      `json:"mcpSent"`
			TmuxPermWord              string           `json:"tmuxPermWord"`
			TmuxUnknownRaw            string           `json:"tmuxUnknownRaw"`
			TmuxUnknownPicks          []string         `json:"tmuxUnknownPicks"`
			TmuxToolLabels            []string         `json:"tmuxToolLabels"`
			TmuxWatchSegs             []string         `json:"tmuxWatchSegs"`
			TmuxPlaceNote             string           `json:"tmuxPlaceNote"`
			TmuxMoveText              string           `json:"tmuxMoveText"`
			TmuxRestartDisabled       bool             `json:"tmuxRestartDisabled"`
			OutsideHasComposer        bool             `json:"outsideHasComposer"`
			OutsideToolLabels         []string         `json:"outsideToolLabels"`
			OutsideCloseNote          string           `json:"outsideCloseNote"`
			OutsideGateEffect         string           `json:"outsideGateEffect"`
			OutsideGateHarsher        []string         `json:"outsideGateHarsher"`
			OutsideGateChoices        int              `json:"outsideGateChoices"`
			OutsideToolsCloseSent     *actionSent      `json:"outsideToolsCloseSent"`
			OutsideCodexHasPie        bool             `json:"outsideCodexHasPie"`
			OutsidePhoneCardPie       []string         `json:"outsidePhoneCardPie"`
			OutsidePhoneCardCloseSent *actionSent      `json:"outsidePhoneCardCloseSent"`
		} `json:"agy"`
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

	// Mobile AgyChat checks.
	a := got.Agy
	if a.AskedModelsBefore != 0 {
		t.Errorf("Agy models asked %d times before opening picker", a.AskedModelsBefore)
	}
	if strings.Join(a.Band, ",") != "clip,think,perm,commands" {
		t.Errorf("Agy phone band = %v, want clip,think,perm,commands", a.Band)
	}
	if a.InitialThink != "gemini-4-pro · High" || a.InitialPerm != "Edits" {
		t.Errorf("Agy initial chips = %q / %q, want gemini-4-pro · High / Edits", a.InitialThink, a.InitialPerm)
	}
	if a.MindInFeed || !strings.Contains(a.Mind, "Checking the router") || a.Note != "Compacted the conversation" ||
		!strings.Contains(a.Checklist, "Edit router") || !strings.Contains(strings.Join(a.RailLabels, "|"), "thinking: 1") {
		t.Errorf("Agy feed missing thinking/note/checklist/rail: mindInFeed=%v mind=%q note=%q checklist=%q rail=%v",
			a.MindInFeed, a.Mind, a.Note, a.Checklist, a.RailLabels)
	}
	if strings.Join(a.ThinkInitial.Stops, ",") != "Low,Medium,High,Extra" || a.ThinkInitial.StopOn != "High" ||
		a.ThinkInitial.Ultra || !a.ThinkInitial.HasEffortHead {
		t.Errorf("Agy initial effort scale = %+v", a.ThinkInitial)
	}
	one("Agy effort pick", a.EffortSent, map[string]any{"effort": "low"})
	one("Agy orchestrator pick", a.OrchSent, map[string]any{"model": "gemini-pro-orchestrator"})
	if len(a.ThinkOrch.Stops) != 0 || a.ThinkOrch.HasEffortHead || a.ChipOrch != "Orchestrator" {
		t.Errorf("Agy orchestrator did not hide effort scale: %+v chip=%q", a.ThinkOrch, a.ChipOrch)
	}
	if strings.Join(a.ThinkBack.Stops, ",") != "Low,Medium,High,Extra" || !a.ThinkBack.HasEffortHead {
		t.Errorf("Agy switching back to Gemini 4 Pro did not restore effort scale: %+v", a.ThinkBack)
	}
	wantAgyModes := []row{{Name: "Plan"}, {Name: "Ask"}, {Name: "Accept edits", On: true}, {Name: "Auto"}}
	if !reflect.DeepEqual(a.Modes, wantAgyModes) {
		t.Errorf("Agy mode sheet rows = %+v, want %+v", a.Modes, wantAgyModes)
	}
	one("Agy mode pick", a.ModeSent, map[string]any{"mode": "plan"})
	if a.PermAfter != "Plan" {
		t.Errorf("Agy mode chip after Plan = %q", a.PermAfter)
	}
	if strings.Join(a.Commands, ",") != "/compact,/goal,/review-skill" || a.InsertedGoal != "/goal " {
		t.Errorf("Agy commands = %v insertedGoal = %q", a.Commands, a.InsertedGoal)
	}
	if strings.Join(a.SlashHints, ",") != "/compact,/goal,/review-skill" {
		t.Errorf("Agy slash hints = %v (leaked Claude commands?)", a.SlashHints)
	}
	if a.BangLabel != "send to session gem" {
		t.Errorf("Agy !ls button label = %q, want plain send (no !shell)", a.BangLabel)
	}
	if a.CompactSent == nil || a.CompactSent.Target != "gem" || a.CompactSent.Params["command"] != "compact" {
		t.Errorf("Agy /compact sent %+v", a.CompactSent)
	}
	if a.PermitTool != "write_file" || !strings.Contains(a.PermitAction, "- old route") ||
		!strings.Contains(a.PermitAction, "+ new route") || strings.Join(a.PermitOptions, "|") != "Allow once|Reject once" ||
		a.PermitSent == nil || a.PermitSent.Params["dialog"] != "perm-agy-1" || a.PermitSent.Params["option"] != float64(1) {
		t.Errorf("Agy permission flow: tool=%q action=%q opts=%v sent=%+v",
			a.PermitTool, a.PermitAction, a.PermitOptions, a.PermitSent)
	}
	if a.AskSent == nil || a.AskSent.Target != "gem" || a.AskSent.Params["ask"] != "ask-agy-1" {
		t.Errorf("Agy ask_question sent %+v", a.AskSent)
	}
	if strings.Join(a.QueueButtons, ",") != "edit,take back" || a.UnqueueSent == nil ||
		a.UnqueueSent.Params["messageId"] != "msg-agy-q1" {
		t.Errorf("Agy queue take-back: buttons=%v sent=%+v", a.QueueButtons, a.UnqueueSent)
	}
	toolsJoined := strings.Join(a.ToolLabels, "|")
	for _, want := range []string{"With Gemini", "MCP servers", "Rename…", "Role…", "Session messages…", "Stop the turn", "Restart the session", "Close the session"} {
		if !strings.Contains(toolsJoined, want) {
			t.Errorf("Agy tools sheet missing %q in %v", want, a.ToolLabels)
		}
	}
	for _, banned := range []string{"Remote Control", "Session info"} {
		if strings.Contains(toolsJoined, banned) {
			t.Errorf("Agy tools sheet leaked Claude-only %q in %v", banned, a.ToolLabels)
		}
	}
	if a.ToolMoveText != "Move to tmux" {
		t.Errorf("Agy ACP tools move button = %q, want Move to tmux", a.ToolMoveText)
	}
	if !strings.Contains(a.ToolResumeNote, "agy --gemini_dir=/home/u/.aacpanel/contours/acme/agy/accounts/g1 --conversation 33333333-3333-4333-8333-333333333333") {
		t.Errorf("Agy resume command note = %q", a.ToolResumeNote)
	}
	if a.McpHasDiscover || strings.Join(a.McpButtons, ",") != "Reconnect" ||
		a.McpSent == nil || a.McpSent.Params["server"] != "aacpanel" || a.McpSent.Params["do"] != "reconnect" {
		t.Errorf("Agy MCP sheet: discover=%v buttons=%v sent=%+v", a.McpHasDiscover, a.McpButtons, a.McpSent)
	}
	if a.TmuxPermWord != "Ask" {
		t.Errorf("Agy tmux mode chip without row.mode = %q, want Ask from catalog", a.TmuxPermWord)
	}
	if !strings.Contains(a.TmuxUnknownRaw, "Animation Speed") || strings.Join(a.TmuxUnknownPicks, "|") != "Close the dialog — Esc" {
		t.Errorf("Agy tmux unknown dialog: raw=%q picks=%v (must show raw with Esc-only fallback)", a.TmuxUnknownRaw, a.TmuxUnknownPicks)
	}
	tmuxToolsJoined := strings.Join(a.TmuxToolLabels, "|")
	for _, want := range []string{"Watch with", "In tmux", "Window on this machine", "MCP servers", "Restart the session", "Close the session"} {
		if !strings.Contains(tmuxToolsJoined, want) {
			t.Errorf("Agy tmux phone tools missing %q in %v", want, a.TmuxToolLabels)
		}
	}
	if strings.Join(a.TmuxWatchSegs, "|") != "Feed|Terminal" || !strings.Contains(a.TmuxPlaceNote, "Remote Control on") ||
		a.TmuxMoveText != "Move to the stream" || a.TmuxRestartDisabled {
		t.Errorf("Agy tmux tools: watch=%v note=%q move=%q restartDisabled=%v",
			a.TmuxWatchSegs, a.TmuxPlaceNote, a.TmuxMoveText, a.TmuxRestartDisabled)
	}
	if a.OutsideHasComposer {
		t.Error("Outside AgyChat on phone rendered a composer")
	}
	if want := "Find in the conversation|Outside the panel|Copy the session ID|Copy the resume command|Close the session"; strings.Join(a.OutsideToolLabels, "|") != want {
		t.Errorf("Outside Agy phone tools = %v, want %s", a.OutsideToolLabels, want)
	}
	if !strings.Contains(a.OutsideCloseNote, "outside the panel") || !strings.Contains(a.OutsideCloseNote, "archive") {
		t.Errorf("Outside Agy close note = %q", a.OutsideCloseNote)
	}
	if !strings.Contains(a.OutsideGateEffect, "outside the panel") || !strings.Contains(a.OutsideGateEffect, "archive") ||
		len(a.OutsideGateHarsher) != 0 || a.OutsideGateChoices != 0 {
		t.Errorf("Outside Agy close gate: effect=%q harsher=%v choices=%d", a.OutsideGateEffect, a.OutsideGateHarsher, a.OutsideGateChoices)
	}
	if a.OutsideToolsCloseSent == nil || a.OutsideToolsCloseSent.Kind != "session.close" || a.OutsideToolsCloseSent.Target != "agy-99999999" {
		t.Errorf("Outside Agy phone tools close sent %+v", a.OutsideToolsCloseSent)
	}
	if a.OutsideCodexHasPie {
		t.Error("Outside Codex card on phone unexpectedly enabled CardPie")
	}
	if strings.Join(a.OutsidePhoneCardPie, "|") != "Close the session" {
		t.Errorf("Outside Agy phone card pie = %v, want only [Close the session]", a.OutsidePhoneCardPie)
	}
	if a.OutsidePhoneCardCloseSent == nil || a.OutsidePhoneCardCloseSent.Kind != "session.close" || a.OutsidePhoneCardCloseSent.Target != "agy-99999999" {
		t.Errorf("Outside Agy phone card close sent %+v", a.OutsidePhoneCardCloseSent)
	}
}
