package check

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// foldSaid is what the title of a settings section says: whether it stands
// open and whether it marks an unsaved edit.
type foldSaid struct {
	Open string `json:"open"`
	Dot  bool   `json:"dot"`
}

// The settings page of a contour: Who works here roster, Claude/Codex tabs
// with identical 8-row skeleton, Session life, raise/copy hints, group drag
// reorder with quiet custom counts, collapsible Paths & routing, Map journal
// undo, Codex terminal restart visibility, and sections that fold by their
// titles and stay folded on the device.
func TestTheContourSettingsPage(t *testing.T) {
	var got struct {
		Restart              restartSettings `json:"restart"`
		CodexRows            []string        `json:"codexRows"`
		TmuxRows             []string        `json:"tmuxRows"`
		Rows                 []string        `json:"rows"`
		Tabs                 []string        `json:"tabs"`
		RosterAgents         []string        `json:"rosterAgents"`
		OpenTab              string          `json:"openTab"`
		Groups               []string        `json:"groups"`
		Sections             []string        `json:"sections"`
		Raise                []string        `json:"raise"`
		Files                string          `json:"files"`
		PathInputs           []string        `json:"pathInputs"`
		DeleteDisabled       bool            `json:"deleteDisabled"`
		AfterRaise           string          `json:"afterRaise"`
		RcNote               string          `json:"rcNote"`
		RaiseLeft            []string        `json:"raiseLeft"`
		AfterDrag            string          `json:"afterDrag"`
		OrderNow             []string        `json:"orderNow"`
		OrderSays            string          `json:"orderSays"`
		Saved                []string        `json:"saved"`
		SheetOnSave          bool            `json:"sheetOnSave"`
		Copies               []string        `json:"copies"`
		UnpinSheet           string          `json:"unpinSheet"`
		Unpin                map[string]any  `json:"unpin"`
		PageHidden           bool            `json:"pageHidden"`
		Entries              []string        `json:"entries"`
		Undo                 bool            `json:"undo"`
		BackToPage           bool            `json:"backToPage"`
		Closed               int             `json:"closed"`
		QuickSummary         string          `json:"quickSummary"`
		QuickSet, QuickUnset map[string]any
		AgyAsksBefore        int            `json:"agyAsksBefore"`
		AgyAsksAfter         int            `json:"agyAsksAfter"`
		AgyRows              []string       `json:"agyRows"`
		AgyRcPanelReason     string         `json:"agyRcPanelReason"`
		AgyProcessReason     string         `json:"agyProcessReason"`
		AgyModels            []string       `json:"agyModels"`
		AgyEfforts           []string       `json:"agyEfforts"`
		AgyTmuxRows          []string       `json:"agyTmuxRows"`
		AgySaved             map[string]any `json:"agySaved"`
		Folds                struct {
			Reset struct {
				foldSaid
				Roster int  `json:"roster"`
				Bar    bool `json:"bar"`
			} `json:"reset"`
			Edited struct {
				foldSaid
				Row bool `json:"row"`
			} `json:"edited"`
			Discarded foldSaid `json:"discarded"`
			Other     struct {
				Life foldSaid `json:"life"`
				Row  bool     `json:"row"`
				Who  foldSaid `json:"who"`
			} `json:"other"`
			Opened struct {
				foldSaid
				Row bool `json:"row"`
			} `json:"opened"`
		} `json:"folds"`
	}
	runFixtureServing(t, "contoursettings.html", phoneScreen, phonePointer, schemaAnswer(map[string]any{}), &got)
	checkRestartSettings(t, got.Restart)
	checkCodexTmuxSettings(t, got.TmuxRows)

	wantRows := "Model|Effort|Permissions|Where it lives|Panel tools|Remote Control|Process & env|" +
		"Context cap|Auto restart|Revive after reboot|Revive at once|Questions to parent|Claim due|First message|After restart|Quick phrases|" +
		"Paths & routing|Map journal"
	if strings.Join(got.Rows, "|") != wantRows {
		t.Errorf("contour Claude rows = %v, want %s", got.Rows, wantRows)
	}
	if strings.Join(got.CodexRows, "|") != wantRows {
		t.Errorf("contour Codex rows = %v, want identical skeleton %s", got.CodexRows, wantRows)
	}
	if got.QuickSummary != "3 phrases" ||
		!reflect.DeepEqual(got.QuickSet, map[string]any{"launchSet": map[string]any{"quick": "Go on\nStatus"}}) ||
		!reflect.DeepEqual(got.QuickUnset, map[string]any{"launchUnset": []any{"quick"}}) {
		t.Errorf("contour quick phrases: summary %q, set %v, unset %v", got.QuickSummary, got.QuickSet, got.QuickUnset)
	}
	if strings.Join(got.Tabs, "|") != "Claude|Codex|Gemini" || strings.Join(got.RosterAgents, "|") != "claude|codex|agy" || got.OpenTab != "Claude" {
		t.Errorf("tabs = %v roster = %v with %q open, want Claude|Codex|Gemini with Claude open", got.Tabs, got.RosterAgents, got.OpenTab)
	}
	if s := strings.Join(got.Sections, " "); !strings.HasPrefix(s, "groups who agents life ") {
		t.Errorf("the contour page reads its sections as %q: its groups stand first, above who works here and the launch settings", s)
	}
	if strings.Join(got.Groups, " ") != "home:1 custom side:" {
		t.Errorf("groups read %v", got.Groups)
	}
	if len(got.Raise) != 1 || got.Raise[0] != "Remote Control is On in 3 of 4 projects — make it this contour's default?" {
		t.Errorf("raise hint reads %v", got.Raise)
	}
	if !strings.Contains(got.Files, "every directory no other contour takes") || len(got.PathInputs) != 0 {
		t.Errorf("routed account shows %q and inputs %v", got.Files, got.PathInputs)
	}
	if !got.DeleteDisabled {
		t.Error("personal contour with groups allows deletion")
	}
	if got.AfterRaise != "1 change" || got.RcNote != "1 of 4 projects follow it · 3 set their own and stay" || len(got.RaiseLeft) != 0 {
		t.Errorf("after raise: %q, note %q, left %v", got.AfterRaise, got.RcNote, got.RaiseLeft)
	}
	if got.AfterDrag != "2 changes" || strings.Join(got.OrderNow, " ") != "side home" || got.OrderSays != "order not saved" {
		t.Errorf("after drag: %q, order %v, said %q", got.AfterDrag, got.OrderNow, got.OrderSays)
	}
	want := []string{
		`PATCH /api/profiles/3 {"launchSet":{"remoteControl":true}}`,
		`PUT /api/profiles/3/groups/order {"ids":[5,3]}`,
	}
	if strings.Join(got.Saved, "|") != strings.Join(want, "|") || got.SheetOnSave {
		t.Errorf("Save sent %v (sheet=%v), want %v", got.Saved, got.SheetOnSave, want)
	}
	if len(got.Copies) != 1 || got.Copies[0] != "3 projects still store Remote Control On themselves — remove the copies?" {
		t.Errorf("copies hint reads %v", got.Copies)
	}
	if !strings.Contains(got.UnpinSheet, "3 projects store Remote Control On themselves — gamma, alpha, beta") || got.Unpin["key"] != "remoteControl" {
		t.Errorf("unpin sheet reads %q and sent %v", got.UnpinSheet, got.Unpin)
	}
	if !got.PageHidden || len(got.Entries) != 2 || !strings.Contains(got.Entries[1], "launch.remoteControl — → true") || !got.Undo {
		t.Errorf("journal: hidden=%v, entries=%v, undo=%v", got.PageHidden, got.Entries, got.Undo)
	}
	if !got.BackToPage || got.Closed != 0 {
		t.Errorf("back from journal: onPage=%v, closed=%d", got.BackToPage, got.Closed)
	}
	if got.AgyAsksBefore != 0 || got.AgyAsksAfter != 1 {
		t.Errorf("contour /api/agy/models asks: before=%d after=%d, want 0 -> 1", got.AgyAsksBefore, got.AgyAsksAfter)
	}
	if strings.Join(got.AgyRows, "|") != wantRows {
		t.Errorf("contour Gemini rows = %v, want identical skeleton %s", got.AgyRows, wantRows)
	}
	if got.AgyRcPanelReason != "Terminal mode only" || got.AgyProcessReason != "Not configurable in Gemini" {
		t.Errorf("contour Gemini reasons: rc=%q process=%q", got.AgyRcPanelReason, got.AgyProcessReason)
	}
	if strings.Join(got.AgyModels, "|") != "Gemini 4 Pro|Gemini 4 Neon|Leave it to Gemini" || strings.Join(got.AgyEfforts, "|") != "Low|High" {
		t.Errorf("contour Gemini models=%v efforts=%v", got.AgyModels, got.AgyEfforts)
	}
	checkCodexTmuxSettings(t, got.AgyTmuxRows)
	wantAgy := map[string]any{"launchSet": map[string]any{
		"agyModel": "gemini-4-neon", "agyEffort": "high", "agyPermissionMode": "acceptEdits",
		"agyTransport": "tmux", "agyRemoteControl": true,
	}}
	if !reflect.DeepEqual(got.AgySaved, wantAgy) {
		t.Errorf("contour Gemini save sent %v, want %v", got.AgySaved, wantAgy)
	}

	folds := got.Folds
	if r := folds.Reset; r.Open != "true" || r.Roster != 3 || r.Bar {
		t.Errorf("the reset in the title of Who works here left it open=%s with %d agents and a bar %v: a reset neither folds nor stays unsaved",
			r.Open, r.Roster, r.Bar)
	}
	if e := folds.Edited; e.Open != "false" || e.Row {
		t.Errorf("Session life pressed by its title stands open=%s with its rows shown %v", e.Open, e.Row)
	}
	if !folds.Edited.Dot {
		t.Error("a folded Session life holding an unsaved Context cap says nothing in its title")
	}
	if folds.Discarded.Dot {
		t.Error("a folded Session life still marks an edit that was discarded")
	}
	if o := folds.Other; o.Life.Open != "false" || o.Row || o.Who.Open != "true" {
		t.Errorf("another contour opened after the fold shows Session life open=%s (rows %v) and Who works here open=%s: the fold is kept by the kind of a section",
			o.Life.Open, o.Row, o.Who.Open)
	}
	if o := folds.Opened; o.Open != "true" || !o.Row {
		t.Errorf("Session life pressed again stands open=%s with its rows shown %v", o.Open, o.Row)
	}
}

// On a machine without the router a contour's paths are edited inside Paths &
// routing, sent only when changed, and a contour with no configDir shows the
// field empty with its own explanation.
func TestTheContourPathsGoOnlyWhenChanged(t *testing.T) {
	var got struct {
		Bin           string         `json:"bin"`
		Renamed       map[string]any `json:"renamed"`
		SheetOnRename bool           `json:"sheetOnRename"`
		ClearSheet    bool           `json:"clearSheet"`
		Cleared       map[string]any `json:"cleared"`
		NoDir         struct {
			Value, Placeholder, Help string
		} `json:"noDir"`
		NoDirRenamed map[string]any `json:"noDirRenamed"`
		NoDirSheet   bool           `json:"noDirSheet"`
	}
	serve := schemaAnswer(map[string]any{})
	serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("paths")) })
	runFixtureServing(t, "contoursettings.html", phoneScreen, phonePointer, serve, &got)
	if got.Bin != "/srv/bin/claude" {
		t.Errorf("claudeBin shown as %q", got.Bin)
	}
	if len(got.Renamed) != 1 || got.Renamed["name"] != "home" || got.SheetOnRename {
		t.Errorf("rename sent %v (sheet=%v)", got.Renamed, got.SheetOnRename)
	}
	if !got.ClearSheet || len(got.Cleared) != 1 || got.Cleared["claudeBin"] != "" {
		t.Errorf("clearing claudeBin: sheet=%v, sent=%v", got.ClearSheet, got.Cleared)
	}
	if got.NoDir.Value != "" || strings.Contains(got.NoDir.Placeholder, ".claude") || !strings.Contains(got.NoDir.Help, "no directory of its own") {
		t.Errorf("contour without configDir reads %+v", got.NoDir)
	}
	if len(got.NoDirRenamed) != 1 || got.NoDirRenamed["name"] != "home" || got.NoDirSheet {
		t.Errorf("rename of contour without configDir sent %v (sheet=%v)", got.NoDirRenamed, got.NoDirSheet)
	}
}

// A new contour is taken from an account of the host the map has none for;
// by hand only on a machine without the router, and as a contour of accounts
// only where the panel's root holds them.
func TestANewContourComesFromTheHostsAccounts(t *testing.T) {
	parallel(t)
	type answer struct {
		Accounts     []string       `json:"accounts"`
		ByHand       bool           `json:"byHand"`
		AccountsDoor bool           `json:"accountsDoor"`
		Sheet        string         `json:"sheet"`
		Sent         map[string]any `json:"sent"`
	}
	for _, c := range []struct {
		mode   string
		prefix string
		byHand bool
	}{{"new", "/srv/proj/Work/", false}, {"bare", "", true}} {
		t.Run(c.mode, func(t *testing.T) {
			var got answer
			serve := schemaAnswer(map[string]any{})
			serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(c.mode)) })
			runFixtureServing(t, "contoursettings.html", phoneScreen, phonePointer, serve, &got)
			if len(got.Accounts) != 1 || !strings.Contains(got.Accounts[0], "/home/u/.claude-profiles/work") {
				t.Errorf("the accounts offered read %v", got.Accounts)
			}
			if got.ByHand != c.byHand || got.AccountsDoor {
				t.Errorf("by hand offered %v, meant %v; a contour of accounts offered %v on a root with none",
					got.ByHand, c.byHand, got.AccountsDoor)
			}
			body, _ := got.Sent["body"].(map[string]any)
			if got.Sent["url"] != "/api/profiles" || body["name"] != "work" || body["configDir"] != "/home/u/.claude-profiles/work" || body["prefix"] != c.prefix {
				t.Errorf("taking the account sent %v", got.Sent)
			}
		})
	}
}

// Where the panel's root holds accounts a contour of accounts alone is made
// from the screen, on a routed machine too.
func TestAContourOfAccountsIsMadeWithoutADirectory(t *testing.T) {
	parallel(t)
	var got struct {
		ByHand  bool           `json:"byHand"`
		Fields  []string       `json:"fields"`
		Unnamed string         `json:"unnamed"`
		Sent    map[string]any `json:"sent"`
	}
	serve := schemaAnswer(map[string]any{})
	serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("accounts")) })
	runFixtureServing(t, "contoursettings.html", phoneScreen, phonePointer, serve, &got)
	if got.ByHand {
		t.Error("a routed machine offers a contour by hand")
	}
	for _, f := range got.Fields {
		if strings.HasPrefix(f, "Config directory") || strings.HasPrefix(f, "Path prefix") || strings.HasPrefix(f, "What to launch with") {
			t.Errorf("the form of a contour of accounts asks %q (fields %v)", f, got.Fields)
		}
	}
	if !strings.Contains(got.Unnamed, "Without a name") {
		t.Errorf("a contour of accounts with no name says %q", got.Unnamed)
	}
	body, _ := got.Sent["body"].(map[string]any)
	if got.Sent["url"] != "/api/profiles" || body["name"] != "team" || body["configDir"] != "" || body["prefix"] != "" || body["claudeBin"] != nil {
		t.Errorf("a contour of accounts went as %v", got.Sent)
	}
}

// Contour rules on the contour settings page add, edit, toggle, reorder, and
// delete through the confirmation gate across both phone cards and desktop table.
func TestTheContourRulesTable(t *testing.T) {
	parallel(t)
	type ruleRow struct {
		Text   string `json:"text"`
		Author string `json:"author"`
		Off    bool   `json:"off"`
	}
	type answer struct {
		MetaInitial      string    `json:"metaInitial"`
		TableDisplay     string    `json:"tableDisplay"`
		InitialRows      []ruleRow `json:"initialRows"`
		OverflowInitial  bool      `json:"overflowInitial"`
		AfterAddMeta     string    `json:"afterAddMeta"`
		AfterAddTexts    []string  `json:"afterAddTexts"`
		AfterEditTexts   []string  `json:"afterEditTexts"`
		AfterToggleMeta  string    `json:"afterToggleMeta"`
		FirstOff         bool      `json:"firstOff"`
		FirstChecked     string    `json:"firstChecked"`
		AfterMoveTexts   []string  `json:"afterMoveTexts"`
		DeleteSheet      bool      `json:"deleteSheet"`
		AfterDeleteMeta  string    `json:"afterDeleteMeta"`
		AfterDeleteTexts []string  `json:"afterDeleteTexts"`
		OverflowFinal    bool      `json:"overflowFinal"`
		Sent             []string  `json:"sent"`
	}

	const rule1 = "Always speak English in commits"
	const rule2 = "Keep migrations append-only across very-long-unbroken-identifier-segment-for-mobile-wrap-check"

	for _, tc := range []struct {
		name    string
		screen  string
		pointer string
		display string
	}{
		{name: "phone", screen: phoneScreen, pointer: phonePointer, display: "block"},
		{name: "desk", screen: deskScreen, pointer: deskPointer, display: "table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got answer
			serve := schemaAnswer(map[string]any{})
			serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("rules"))
			})
			runFixtureServing(t, "contoursettings.html", tc.screen, tc.pointer, serve, &got)

			if got.MetaInitial != "1 of 2 active" || got.TableDisplay != tc.display {
				t.Fatalf("initial meta=%q display=%q, want 1 of 2 active / %s", got.MetaInitial, got.TableDisplay, tc.display)
			}
			if len(got.InitialRows) != 2 || got.InitialRows[0].Author != "panel" || got.InitialRows[0].Off || got.InitialRows[1].Author != "claude-main" || !got.InitialRows[1].Off {
				t.Fatalf("initial rows = %+v", got.InitialRows)
			}
			if got.AfterAddMeta != "2 of 3 active" || strings.Join(got.AfterAddTexts, "|") != rule1+"|"+rule2+"|Never push to main directly" {
				t.Errorf("after add: meta=%q texts=%v", got.AfterAddMeta, got.AfterAddTexts)
			}
			if strings.Join(got.AfterEditTexts, "|") != rule1+"|"+rule2+"|Never push directly to main" {
				t.Errorf("after edit: texts=%v", got.AfterEditTexts)
			}
			if got.AfterToggleMeta != "1 of 3 active" || !got.FirstOff || got.FirstChecked != "false" {
				t.Errorf("after toggle: meta=%q firstOff=%v firstChecked=%q", got.AfterToggleMeta, got.FirstOff, got.FirstChecked)
			}
			if strings.Join(got.AfterMoveTexts, "|") != rule1+"|Never push directly to main|"+rule2 {
				t.Errorf("after move: texts=%v", got.AfterMoveTexts)
			}
			if !got.DeleteSheet || got.AfterDeleteMeta != "1 of 2 active" || strings.Join(got.AfterDeleteTexts, "|") != "Never push directly to main|"+rule2 {
				t.Errorf("after delete: sheet=%v meta=%q texts=%v", got.DeleteSheet, got.AfterDeleteMeta, got.AfterDeleteTexts)
			}
			if got.OverflowInitial || got.OverflowFinal {
				t.Errorf("horizontal overflow detected: initial=%v final=%v", got.OverflowInitial, got.OverflowFinal)
			}
		})
	}
}
