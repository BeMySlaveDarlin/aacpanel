package check

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// At a desk the band of a codex thread holds the paperclip, how it thinks and
// what it may do, with what the turn made at its right end; while the thread
// plans, the word keeps the model, since a desk has the room. Each word opens
// a menu over the composer — the plan, the models by number and the scale of
// efforts; the three modes by number and the sandbox in a line under them. A
// number or a press picks one setting and puts the menu down, and a press
// outside puts it down and sends nothing.
func TestTheBandOfACodexThreadOpensMenusAtADesk(t *testing.T) {
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built — run make front first")
	}
	type cardInfo struct {
		Name     string `json:"name"`
		Tone     string `json:"tone"`
		Say      string `json:"say"`
		Agent    string `json:"agent"`
		AgentKey string `json:"agentKey"`
		Mode     string `json:"mode"`
		Place    string `json:"place"`
		RCOn     bool   `json:"rcOn"`
	}
	var got struct {
		PlanWord string   `json:"planWord"`
		Procs    []string `json:"procs"`
		Thread   []string `json:"thread"`
		GoalPane struct {
			MenuDown bool `json:"menuDown"`
			Back     bool `json:"back"`
		} `json:"goalPane"`
		Band  []string `json:"band"`
		Think struct {
			Label  string   `json:"label"`
			Plan   bool     `json:"plan"`
			Models []string `json:"models"`
			Stops  []string `json:"stops"`
		} `json:"think"`
		ByNumber []map[string]any `json:"byNumber"`
		Closed   bool             `json:"closed"`
		Perm     struct {
			Label string   `json:"label"`
			Rows  []string `json:"rows"`
			Note  string   `json:"note"`
		} `json:"perm"`
		ByPress  []map[string]any `json:"byPress"`
		PermWord string           `json:"permWord"`
		Away     struct {
			Closed bool `json:"closed"`
			Sent   int  `json:"sent"`
		} `json:"away"`
		OwnLabels []string `json:"ownLabels"`
		AgyDesk   struct {
			HeadAgent *struct {
				Text  string `json:"text"`
				Agent string `json:"agent"`
				Tip   string `json:"tip"`
			} `json:"headAgent"`
			Tabs  []string `json:"tabs"`
			Band  []string `json:"band"`
			Think struct {
				Models []string `json:"models"`
				Stops  []string `json:"stops"`
			} `json:"think"`
			OrchSent    []map[string]any `json:"orchSent"`
			OrchStops   []string         `json:"orchStops"`
			Modes       []string         `json:"modes"`
			ModeSent    []map[string]any `json:"modeSent"`
			PermWord    string           `json:"permWord"`
			Commands    []string         `json:"commands"`
			CompactSent *struct {
				Kind   string         `json:"kind"`
				Target string         `json:"target"`
				Params map[string]any `json:"params"`
			} `json:"compactSent"`
			SessionPie      []string `json:"sessionPie"`
			TmuxTabs        []string `json:"tmuxTabs"`
			TmuxPlace       string   `json:"tmuxPlace"`
			TmuxTermMounted bool     `json:"tmuxTermMounted"`
			TmuxSessionPie  []string `json:"tmuxSessionPie"`
			TmuxSwitchTitle string   `json:"tmuxSwitchTitle"`
			TmuxSwitchSent  *struct {
				Kind   string         `json:"kind"`
				Target string         `json:"target"`
				Params map[string]any `json:"params"`
			} `json:"tmuxSwitchSent"`
			OutsideSessionPie []string `json:"outsideSessionPie"`
		} `json:"agyDesk"`
		AgyCards struct {
			Live                cardInfo `json:"live"`
			Tmux                cardInfo `json:"tmux"`
			Sleep               cardInfo `json:"sleep"`
			Ask                 cardInfo `json:"ask"`
			Perm                cardInfo `json:"perm"`
			Outside             cardInfo `json:"outside"`
			Pie                 []string `json:"pie"`
			WaitingPie          []string `json:"waitingPie"`
			CloseEffect         string   `json:"closeEffect"`
			CloseHarsher        []string `json:"closeHarsher"`
			OutsidePie          []string `json:"outsidePie"`
			OutsideCloseEffect  string   `json:"outsideCloseEffect"`
			OutsideCloseHarsher []string `json:"outsideCloseHarsher"`
			OutsideCloseSent    *struct {
				Kind   string         `json:"kind"`
				Target string         `json:"target"`
				Params map[string]any `json:"params"`
			} `json:"outsideCloseSent"`
			OutsideCodexPie  bool     `json:"outsideCodexPie"`
			OutsideCodexMenu []string `json:"outsideCodexMenu"`
			ForbiddenAsked   []string `json:"forbiddenAsked"`
		} `json:"agyCards"`
	}
	runWideFixture(t, "codexdesk.html", &got)

	if got.PlanWord != "Plan" {
		t.Errorf("the permissions word of a planning thread at a desk reads %q, expected Plan", got.PlanWord)
	}
	if strings.Join(got.Band, ",") != "clip,think,perm,thread" {
		t.Errorf("the band at a desk holds %v, expected the paperclip, the three words and the work at its end", got.Band)
	}
	if strings.Join(got.Procs, "|") != "background processes: 3 running|subagents: none" {
		t.Errorf("the end of the band counts %v, expected the background processes and the agents", got.Procs)
	}
	if strings.Join(got.Thread, "|") != "1 Compact|2 Review|3 Rename|4 Goal|5 Wrap up" || !got.GoalPane.MenuDown || got.GoalPane.Back {
		t.Errorf("the menu of the thread is %v, and its goal opens as %+v — a sheet with nothing to go back to", got.Thread, got.GoalPane)
	}
	if got.Think.Label != "how codex thinks" || got.Think.Plan ||
		strings.Join(got.Think.Models, "|") != "1 gpt-6-astra|2 gpt-6-astra-mini" ||
		strings.Join(got.Think.Stops, ",") != "Low,Medium,High,Extra" {
		t.Errorf("the menu of how codex thinks is %+v", got.Think)
	}
	if !reflect.DeepEqual(got.ByNumber, []map[string]any{{"model": "gpt-6-astra-mini"}}) || !got.Closed {
		t.Errorf("the number 2 sent %v and put the menu down %v, expected the second model alone", got.ByNumber, got.Closed)
	}
	if got.Perm.Label != "what codex may do" ||
		strings.Join(got.Perm.Rows, "|") != "1 Plan|2 Ask|3 Accept edits|4 Auto" ||
		got.Perm.Note != "writes nothing · beyond it codex asks you · full access only when a thread starts" {
		t.Errorf("the menu of what codex may do is %+v", got.Perm)
	}
	if !reflect.DeepEqual(got.ByPress, []map[string]any{{"mode": "acceptEdits"}}) || got.PermWord != "Accept edits" {
		t.Errorf("the press on Accept edits sent %v and the word reads %q", got.ByPress, got.PermWord)
	}
	if !got.Away.Closed || got.Away.Sent != 0 {
		t.Errorf("a press outside the menu left it %v and sent %d requests", !got.Away.Closed, got.Away.Sent)
	}

	if strings.Join(got.OwnLabels, "|") != "Gemini|gemini gemini-4-pro|gemini acceptEdits|gemini RC" {
		t.Errorf("ownLabel for agy = %v", got.OwnLabels)
	}

	ad := got.AgyDesk
	if ad.HeadAgent == nil || ad.HeadAgent.Text != "Gemini" || ad.HeadAgent.Agent != "agy" ||
		!strings.Contains(ad.HeadAgent.Tip, "Gemini session") {
		t.Errorf("Agy desktop header agent = %+v", ad.HeadAgent)
	}
	if strings.Join(ad.Tabs, ",") != "Feed,Terminal⇢" {
		t.Errorf("Agy stream desktop tabs = %v, want Feed,Terminal⇢", ad.Tabs)
	}
	if strings.Join(ad.Band, ",") != "clip,think,perm,commands" {
		t.Errorf("Agy desktop band = %v", ad.Band)
	}
	if strings.Join(ad.Think.Models, "|") != "1 Gemini 4 Pro|2 Orchestrator" ||
		strings.Join(ad.Think.Stops, ",") != "Low,Medium,High,Extra" {
		t.Errorf("Agy desktop think menu = %+v", ad.Think)
	}
	if !reflect.DeepEqual(ad.OrchSent, []map[string]any{{"model": "gemini-pro-orchestrator"}}) || len(ad.OrchStops) != 0 {
		t.Errorf("Agy desktop orchestrator switch sent %v, reopened stops %v", ad.OrchSent, ad.OrchStops)
	}
	if strings.Join(ad.Modes, "|") != "1 Plan|2 Ask|3 Accept edits|4 Auto" ||
		!reflect.DeepEqual(ad.ModeSent, []map[string]any{{"mode": "auto"}}) || ad.PermWord != "Auto" {
		t.Errorf("Agy desktop mode menu: rows=%v sent=%v word=%q", ad.Modes, ad.ModeSent, ad.PermWord)
	}
	// The tenth command has no number key, and its row shows none.
	if strings.Join(ad.Commands, "|") != "1 /compact|2 /goal|3 /skill-03|4 /skill-04|5 /skill-05|6 /skill-06|"+
		"7 /skill-07|8 /skill-08|9 /skill-09| /skill-10| Wrap up" ||
		ad.CompactSent == nil || ad.CompactSent.Target != "gem-desk" || ad.CompactSent.Params["command"] != "compact" {
		t.Errorf("Agy desktop commands menu: rows=%v sent=%+v", ad.Commands, ad.CompactSent)
	}
	pieJoined := strings.Join(ad.SessionPie, "|")
	for _, want := range []string{"Rename…", "Role…", "Session messages…", "Move to tmux", "MCP servers", "Stop the turn", "Reset context", "Restart the session", "Close the session"} {
		if !strings.Contains(pieJoined, want) {
			t.Errorf("Agy desktop SessionPie missing %q in %v", want, ad.SessionPie)
		}
	}
	for _, banned := range []string{"Remote Control", "Open the window", "Session info"} {
		if strings.Contains(pieJoined, banned) {
			t.Errorf("Agy desktop SessionPie leaked %q in %v", banned, ad.SessionPie)
		}
	}
	if strings.Join(ad.TmuxTabs, ",") != "Feed,Terminal" || !ad.TmuxTermMounted {
		t.Errorf("Agy tmux desktop tabs = %v termMounted = %v", ad.TmuxTabs, ad.TmuxTermMounted)
	}
	if !strings.Contains(ad.TmuxPlace, "tmux") || !strings.Contains(ad.TmuxPlace, "RC") {
		t.Errorf("Agy tmux header button = %q, want tmux + RC", ad.TmuxPlace)
	}
	tmuxPieJoined := strings.Join(ad.TmuxSessionPie, "|")
	for _, want := range []string{"Move to the stream", "Window on ", "MCP servers", "Restart the session", "Close the session"} {
		if !strings.Contains(tmuxPieJoined, want) {
			t.Errorf("Agy tmux SessionTools dropdown missing %q in %v", want, ad.TmuxSessionPie)
		}
	}
	for _, banned := range []string{"Stop the turn", "Remote Control", "Session info"} {
		if strings.Contains(tmuxPieJoined, banned) {
			t.Errorf("Agy tmux SessionPie leaked %q in %v", banned, ad.TmuxSessionPie)
		}
	}
	if !strings.Contains(ad.TmuxSwitchTitle, "Move gem-tmux to the stream") || ad.TmuxSwitchSent == nil ||
		ad.TmuxSwitchSent.Kind != "session.switch" || ad.TmuxSwitchSent.Target != "gem-tmux" || ad.TmuxSwitchSent.Params["to"] != "stream" {
		t.Errorf("Agy tmux switch: title=%q sent=%+v", ad.TmuxSwitchTitle, ad.TmuxSwitchSent)
	}
	if want := "Copy the session ID|Copy the resume command|Close the session"; strings.Join(ad.OutsideSessionPie, "|") != want {
		t.Errorf("Outside Agy desktop SessionPie = %v, want %s", ad.OutsideSessionPie, want)
	}

	ac := got.AgyCards
	if ac.Live.Agent != "Gemini" || ac.Live.AgentKey != "agy" || ac.Live.Mode != "Edits" || ac.Live.Place != "stream" {
		t.Errorf("Agy live card = %+v", ac.Live)
	}
	if ac.Tmux.Agent != "Gemini" || ac.Tmux.Place != "tmux" || !ac.Tmux.RCOn {
		t.Errorf("Agy tmux card = %+v, want Gemini + tmux + RC on", ac.Tmux)
	}
	if ac.Sleep.Tone != "paused" || !strings.Contains(ac.Sleep.Say, "sleeping") {
		t.Errorf("Agy sleeping card = %+v", ac.Sleep)
	}
	if ac.Ask.Tone != "wait" || !strings.Contains(ac.Ask.Say, "asks Layout") {
		t.Errorf("Agy ask waiting card = %+v", ac.Ask)
	}
	if ac.Perm.Tone != "wait" || ac.Perm.Say != "allow" {
		t.Errorf("Agy permission waiting card = %+v", ac.Perm)
	}
	if ac.Outside.Place != "outside" || ac.Outside.Name != "shop" {
		t.Errorf("Agy outside card = %+v", ac.Outside)
	}
	cardJoined := strings.Join(ac.Pie, "|")
	for _, want := range []string{"Open", "Pin the group", "Pause…", "Move to tmux", "MCP servers", "Rename…", "Stop the turn", "Reset context", "Restart the session", "Close the session"} {
		if !strings.Contains(cardJoined, want) {
			t.Errorf("Agy desktop card list missing %q in %v", want, ac.Pie)
		}
	}
	if !strings.Contains(strings.Join(ac.WaitingPie, "|"), "Stop the turn") {
		t.Errorf("Waiting Agy desktop card list missing Stop the turn in %v", ac.WaitingPie)
	}
	if !strings.Contains(ac.CloseEffect, "Gemini") || len(ac.CloseHarsher) != 0 {
		t.Errorf("Agy close confirmation: effect=%q harsher=%v (must have no kill escalation)", ac.CloseEffect, ac.CloseHarsher)
	}
	if want := "Open|Copy the session ID|Copy the resume command|Close the session"; strings.Join(ac.OutsidePie, "|") != want {
		t.Errorf("Outside Agy desktop card list = %v, want %s", ac.OutsidePie, want)
	}
	if !strings.Contains(ac.OutsideCloseEffect, "outside the panel") || !strings.Contains(ac.OutsideCloseEffect, "archive") || len(ac.OutsideCloseHarsher) != 0 {
		t.Errorf("Outside Agy desktop close gate: effect=%q harsher=%v", ac.OutsideCloseEffect, ac.OutsideCloseHarsher)
	}
	if ac.OutsideCloseSent == nil || ac.OutsideCloseSent.Kind != "session.close" || ac.OutsideCloseSent.Target != "agy-88888888" {
		t.Errorf("Outside Agy desktop card close sent %+v", ac.OutsideCloseSent)
	}
	if ac.OutsideCodexPie || strings.Contains(strings.Join(ac.OutsideCodexMenu, "|"), "Close") {
		t.Errorf("Outside Codex desktop card leaked close/pie: pie=%v menu=%v", ac.OutsideCodexPie, ac.OutsideCodexMenu)
	}
	if len(ac.ForbiddenAsked) != 0 {
		t.Errorf("Agy desktop UI probed Claude-only endpoints: %v", ac.ForbiddenAsked)
	}
}
