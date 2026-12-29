package check

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type deskBtn struct {
	Name     string `json:"name"`
	Text     string `json:"text"`
	Disabled bool   `json:"disabled"`
	Why      string `json:"why"`
	Title    string `json:"title"`
}

type deskPanelView struct {
	IsB       bool      `json:"isB"`
	Sections  []string  `json:"sections"`
	Buttons   []deskBtn `json:"buttons"`
	QuietText string    `json:"quietText"`
	Branch    string    `json:"branch"`
	SplitRow  bool      `json:"splitRow"`
	WinCheck  bool      `json:"winCheck"`
	RCLink    string    `json:"rcLink"`
	Note      string    `json:"note"`
}

type deskActionResult struct {
	UsedGate bool `json:"usedGate"`
	Sent     struct {
		Kind   string         `json:"kind"`
		Target string         `json:"target"`
		Params map[string]any `json:"params"`
	} `json:"sent"`
}

func deskBtnOf(v deskPanelView, name string) (deskBtn, bool) {
	for _, b := range v.Buttons {
		if b.Name == name {
			return b, true
		}
	}
	return deskBtn{}, false
}

func deskNames(v deskPanelView) []string {
	out := make([]string, len(v.Buttons))
	for i, b := range v.Buttons {
		out[i] = b.Name
	}
	return out
}

// The desktop session panel arranges controls by domain across Claude, Codex
// and Gemini, keeps Stop strictly to active turns, exposes Restart on non-home
// Claude sessions, preserves shortened views for special states, avoids
// duplicating card controls, and stacks into one column inside a narrow host.
func TestDesktopSessionPanelBehaviorAndStates(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	var got struct {
		ClaudeIdle      deskPanelView    `json:"claudeIdle"`
		ClaudeLooks     []string         `json:"claudeLooks"`
		HeaderPausePie  bool             `json:"headerPausePie"`
		ClaudeRestart   deskActionResult `json:"claudeRestart"`
		ClaudeReset     deskActionResult `json:"claudeReset"`
		ClaudeClose     deskActionResult `json:"claudeClose"`
		ClaudeConvert   deskActionResult `json:"claudeConvert"`
		ClaudeBusy      deskPanelView    `json:"claudeBusy"`
		ClaudeStop      deskActionResult `json:"claudeStop"`
		ClaudeWaiting   deskPanelView    `json:"claudeWaiting"`
		ClaudeNoParent  deskPanelView    `json:"claudeNoParent"`
		ClaudeHome      deskPanelView    `json:"claudeHome"`
		CodexIdle       deskPanelView    `json:"codexIdle"`
		CodexBusy       deskPanelView    `json:"codexBusy"`
		CodexTurnOver   deskPanelView    `json:"codexTurnOver"`
		CodexTmux       deskPanelView    `json:"codexTmux"`
		CodexCard       deskPanelView    `json:"codexCard"`
		CodexCardRename string           `json:"codexCardRename"`
		AgyIdle         deskPanelView    `json:"agyIdle"`
		AgyBusy         deskPanelView    `json:"agyBusy"`
		AgyTurnOverStop deskActionResult `json:"agyTurnOverStop"`
		AgyTmux         deskPanelView    `json:"agyTmux"`
		Closed          deskPanelView    `json:"closed"`
		Bg              deskPanelView    `json:"bg"`
		OutsideClaude   deskPanelView    `json:"outsideClaude"`
		OutsideCodex    deskPanelView    `json:"outsideCodex"`
		OutsideAgy      deskPanelView    `json:"outsideAgy"`
		UnknownExec     deskPanelView    `json:"unknownExec"`
		ClaudeCard      deskPanelView    `json:"claudeCard"`
		ClaudeCardBar   []string         `json:"claudeCardBar"`
		CardRestart     deskActionResult `json:"cardRestart"`
		CardConvert     deskActionResult `json:"cardConvert"`
		Layout          struct {
			WideTracks   int  `json:"wideTracks"`
			NarrowTracks int  `json:"narrowTracks"`
			InViewport   bool `json:"inViewport"`
		} `json:"layout"`
	}
	runWideFixture(t, "sessiondesk.html", &got)

	// 1. Non-home Claude stream idle: Restart present and enabled, Stop absent,
	//    MCP servers and Session info present, Parent + Detach paired on one row,
	//    compact window checkbox under Move to tmux, RC link and branch shown.
	ci := got.ClaudeIdle
	if !ci.IsB || strings.Join(ci.Sections, ",") != "Engine & host,Session & map" {
		t.Fatalf("claude idle panel structure: isB=%v sections=%v", ci.IsB, ci.Sections)
	}
	if b, ok := deskBtnOf(ci, "Restart the session"); !ok || b.Disabled || b.Text != "Restart" {
		t.Errorf("non-home claude idle must show enabled Restart button with full aria-label: found=%v btn=%+v", ok, b)
	}
	if _, ok := deskBtnOf(ci, "Stop the turn"); ok {
		t.Errorf("idle claude session must not render Stop the turn: %v", deskNames(ci))
	}
	for _, want := range []string{
		"Restart the session", "Pause…", "Reset context", "Close the session",
		"Convert to Codex", "Convert to Gemini", "MCP servers", "Session info",
		"Move to tmux", "Turn Remote Control off", "Pin the group of lead",
		"Stand under…", "Detach from parent", "Rename…", "Role…", "Session messages…",
		"Copy the session ID", "Copy the resume command",
	} {
		if _, ok := deskBtnOf(ci, want); !ok {
			t.Errorf("non-home claude idle missing %q in %v", want, deskNames(ci))
		}
	}
	if !ci.SplitRow || !ci.WinCheck || ci.RCLink != "https://claude.ai/code/session_abc" || ci.Branch != "feat/menu" {
		t.Errorf("claude idle extras: splitRow=%v winCheck=%v rcLink=%q branch=%q", ci.SplitRow, ci.WinCheck, ci.RCLink, ci.Branch)
	}
	if strings.Join(got.ClaudeLooks, ",") != "mcp,status" {
		t.Errorf("claude MCP / Session info opened looks %v, want [mcp status]", got.ClaudeLooks)
	}
	if !got.HeaderPausePie {
		t.Error("Pause in the desktop header panel did not open PausePie")
	}

	// Header actions call the exact same action kinds and params through the gate.
	if !got.ClaudeRestart.UsedGate || got.ClaudeRestart.Sent.Kind != "session.restart" ||
		got.ClaudeRestart.Sent.Target != "shop" || got.ClaudeRestart.Sent.Params["prepare"] != true {
		t.Errorf("non-home claude header restart: %+v", got.ClaudeRestart)
	}
	if !got.ClaudeReset.UsedGate || got.ClaudeReset.Sent.Kind != "session.reset" || got.ClaudeReset.Sent.Target != "shop" {
		t.Errorf("claude header reset: %+v", got.ClaudeReset)
	}
	if !got.ClaudeClose.UsedGate || got.ClaudeClose.Sent.Kind != "session.close" || got.ClaudeClose.Sent.Target != "shop" {
		t.Errorf("claude header close: %+v", got.ClaudeClose)
	}
	if !got.ClaudeConvert.UsedGate || got.ClaudeConvert.Sent.Kind != "session.convert" ||
		got.ClaudeConvert.Sent.Target != "shop" || got.ClaudeConvert.Sent.Params["agent"] != "codex" {
		t.Errorf("claude header convert: %+v", got.ClaudeConvert)
	}

	// Busy and waiting Claude show Stop; Stop fires session.stop without a gate.
	if b, ok := deskBtnOf(got.ClaudeBusy, "Stop the turn"); !ok || b.Disabled {
		t.Errorf("busy claude must show enabled Stop the turn: found=%v btn=%+v", ok, b)
	}
	if got.ClaudeStop.UsedGate || got.ClaudeStop.Sent.Kind != "session.stop" || got.ClaudeStop.Sent.Target != "shop" {
		t.Errorf("claude Stop action: %+v", got.ClaudeStop)
	}
	if b, ok := deskBtnOf(got.ClaudeWaiting, "Stop the turn"); !ok || b.Disabled {
		t.Errorf("waiting claude must show enabled Stop the turn: found=%v btn=%+v", ok, b)
	}
	if got.ClaudeNoParent.SplitRow {
		t.Error("claude without parent rendered a split Parent+Detach row")
	}
	if _, ok := deskBtnOf(got.ClaudeNoParent, "Detach from parent"); ok {
		t.Error("claude without parent rendered Detach from parent")
	}

	// Home Claude keeps Restart and Reset, omits Close.
	if _, ok := deskBtnOf(got.ClaudeHome, "Restart the session"); !ok {
		t.Error("home claude missing Restart the session")
	}
	if _, ok := deskBtnOf(got.ClaudeHome, "Close the session"); ok {
		t.Error("home claude leaked Close the session")
	}

	// 2. Codex: Stop only on active own turn (absent on idle and turnOver),
	//    Skills + MCP + Rename present, quiet daemon line (no move/RC/Session info),
	//    Close title keeps CODEX_CLOSE meaning, tmux disables Restart/Reset.
	if _, ok := deskBtnOf(got.CodexIdle, "Stop the turn"); ok {
		t.Errorf("idle codex must not show Stop the turn: %v", deskNames(got.CodexIdle))
	}
	if b, ok := deskBtnOf(got.CodexBusy, "Stop the turn"); !ok || b.Disabled {
		t.Errorf("busy codex must show enabled Stop the turn: found=%v btn=%+v", ok, b)
	}
	if _, ok := deskBtnOf(got.CodexTurnOver, "Stop the turn"); ok {
		t.Errorf("codex with turnOver must not show Stop the turn: %v", deskNames(got.CodexTurnOver))
	}
	for _, want := range []string{"Convert to Claude Code", "Convert to Gemini", "MCP servers", "Skills", "Rename…"} {
		if _, ok := deskBtnOf(got.CodexIdle, want); !ok {
			t.Errorf("codex idle missing %q in %v", want, deskNames(got.CodexIdle))
		}
	}
	for _, banned := range []string{"Move to tmux", "Session info", "Turn Remote Control on", "Turn Remote Control off"} {
		if _, ok := deskBtnOf(got.CodexIdle, banned); ok {
			t.Errorf("codex idle leaked %q", banned)
		}
	}
	if !strings.Contains(got.CodexIdle.QuietText, "Codex daemon") {
		t.Errorf("codex daemon quiet line = %q", got.CodexIdle.QuietText)
	}
	if cb, ok := deskBtnOf(got.CodexIdle, "Close the session"); !ok || !strings.Contains(cb.Title, "the daemon unloads it") {
		t.Errorf("codex Close button title lost CODEX_CLOSE note: found=%v btn=%+v", ok, cb)
	}
	if rb, ok := deskBtnOf(got.CodexTmux, "Restart the session"); !ok || !rb.Disabled || !strings.Contains(rb.Why, "Codex terminal") {
		t.Errorf("codex tmux Restart: found=%v btn=%+v", ok, rb)
	}
	if rsb, ok := deskBtnOf(got.CodexTmux, "Reset context"); !ok || !rsb.Disabled || !strings.Contains(rsb.Why, "Codex terminal") {
		t.Errorf("codex tmux Reset: found=%v btn=%+v", ok, rsb)
	}
	if got.CodexCardRename != "billing" {
		t.Errorf("codex card RenamePane opened with value %q, want billing", got.CodexCardRename)
	}

	// 3. Gemini (agy): Stop only while busy, MCP + Move + window checkbox, no RC/Skills/Session info.
	if _, ok := deskBtnOf(got.AgyIdle, "Stop the turn"); ok {
		t.Errorf("idle Gemini must not show Stop the turn: %v", deskNames(got.AgyIdle))
	}
	if b, ok := deskBtnOf(got.AgyBusy, "Stop the turn"); !ok || b.Disabled ||
		!strings.Contains(b.Title, "background commands") || !strings.Contains(b.Title, "subagents") {
		t.Errorf("busy Gemini must show enabled Stop the turn warning about background work: found=%v btn=%+v", ok, b)
	}
	if !got.AgyTurnOverStop.UsedGate || got.AgyTurnOverStop.Sent.Kind != "session.stop" ||
		got.AgyTurnOverStop.Sent.Target != "gem-desk" || len(got.AgyTurnOverStop.Sent.Params) != 0 {
		t.Errorf("Gemini turnOver desktop Stop must confirm through the gate: %+v", got.AgyTurnOverStop)
	}
	if !got.AgyIdle.WinCheck {
		t.Error("stream Gemini missing window checkbox under Move to tmux")
	}
	for _, banned := range []string{"Skills", "Session info", "Turn Remote Control on", "Turn Remote Control off"} {
		if _, ok := deskBtnOf(got.AgyIdle, banned); ok {
			t.Errorf("Gemini leaked %q", banned)
		}
	}
	if rsb, ok := deskBtnOf(got.AgyTmux, "Reset context"); !ok || !rsb.Disabled || !strings.Contains(rsb.Why, "move to the stream") {
		t.Errorf("tmux Gemini Reset: found=%v btn=%+v", ok, rsb)
	}
	if _, ok := deskBtnOf(got.AgyTmux, "Window on this machine — Open"); !ok {
		t.Errorf("tmux Gemini missing Window control in %v", deskNames(got.AgyTmux))
	}

	// 4. Special states keep shortened views without dead controls.
	if got.Closed.IsB || len(got.Closed.Buttons) != 0 || !strings.Contains(got.Closed.Note, "closed") {
		t.Errorf("closed view: %+v", got.Closed)
	}
	if got.Bg.IsB {
		t.Errorf("background session rendered two-column panel B: %+v", got.Bg)
	}
	for name, view := range map[string]deskPanelView{
		"outsideClaude": got.OutsideClaude, "outsideCodex": got.OutsideCodex, "outsideAgy": got.OutsideAgy,
	} {
		if view.IsB {
			t.Errorf("%s rendered two-column panel B", name)
		}
		for _, banned := range []string{"Restart the session", "Reset context", "Convert to Codex", "Convert to Claude Code"} {
			if _, ok := deskBtnOf(view, banned); ok {
				t.Errorf("%s leaked %q", name, banned)
			}
		}
	}
	if _, ok := deskBtnOf(got.OutsideClaude, "Close the session"); ok {
		t.Error("outside Claude leaked Close the session")
	}
	if _, ok := deskBtnOf(got.OutsideCodex, "Close the session"); ok {
		t.Error("outside Codex leaked Close the session")
	}
	if _, ok := deskBtnOf(got.OutsideAgy, "Close the session"); !ok {
		t.Error("outside Gemini missing Close the session")
	}
	for _, mustDisable := range []string{"Restart the session", "Stop the turn", "Reset context", "Close the session", "Convert to Codex", "Rename…", "Role…", "Session messages…"} {
		if b, ok := deskBtnOf(got.UnknownExec, mustDisable); !ok || !b.Disabled || !strings.Contains(b.Why, "the host does not know") {
			t.Errorf("unknown exec %q: found=%v btn=%+v", mustDisable, ok, b)
		}
	}

	// 5. Desktop card context menu: narrow Open | Project terminal bar above panel B,
	//    no duplicated Pin or Pause, and identical action payloads to the header.
	if !slices.Equal(got.ClaudeCardBar, []string{"Open", "Terminal of the project"}) {
		t.Errorf("card bar = %v, want [Open, Terminal of the project]", got.ClaudeCardBar)
	}
	pinCount, pauseCount := 0, 0
	for _, b := range got.ClaudeCard.Buttons {
		if strings.HasPrefix(b.Name, "Pin ") || strings.HasPrefix(b.Name, "Unpin ") {
			pinCount++
		}
		if b.Name == "Pause…" || b.Name == "Continue now" {
			pauseCount++
		}
	}
	if pinCount != 1 || pauseCount != 1 {
		t.Errorf("card menu duplicated Pin (%d) or Pause (%d): %v", pinCount, pauseCount, deskNames(got.ClaudeCard))
	}
	if !reflect.DeepEqual(got.CardRestart, got.ClaudeRestart) {
		t.Errorf("card Restart %+v differs from header Restart %+v", got.CardRestart, got.ClaudeRestart)
	}
	if !reflect.DeepEqual(got.CardConvert, got.ClaudeConvert) {
		t.Errorf("card Convert %+v differs from header Convert %+v", got.CardConvert, got.ClaudeConvert)
	}

	// 6. Narrow desktop column folds panel B into one column and stays inside the viewport.
	if got.Layout.WideTracks != 2 || got.Layout.NarrowTracks != 1 || !got.Layout.InViewport {
		t.Errorf("narrow folding: %+v (want wideTracks=2 narrowTracks=1 inViewport=true)", got.Layout)
	}
}
