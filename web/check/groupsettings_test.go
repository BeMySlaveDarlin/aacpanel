package check

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The settings page of a group: a full inheritance level between contour and
// project with agent tabs, preview, unified Save, Reset all, quiet override
// counts on projects (no Set for all button), nearby directories, contour move
// guard, drag reorder, move-all, project overlay and a folded agents'
// section that marks an unsaved edit of an agent not open.
func TestTheGroupPageIsALaunchLevel(t *testing.T) {
	var got struct {
		Tabs             []string       `json:"tabs"`
		RosterAgents     []string       `json:"rosterAgents"`
		HasSetForAll     bool           `json:"hasSetForAll"`
		Rows             []string       `json:"rows"`
		Sections         []string       `json:"sections"`
		Nearby           []string       `json:"nearby"`
		Danger           string         `json:"danger"`
		Blocked          string         `json:"blocked"`
		BackClears       bool           `json:"backClears"`
		Previews         int            `json:"previews"`
		CustomCount      string         `json:"customCount"`
		Order            []string       `json:"order"`
		Saved            []string       `json:"saved"`
		SheetOnSave      bool           `json:"sheetOnSave"`
		ResetSent        map[string]any `json:"resetSent"`
		AddSheet         string         `json:"addSheet"`
		Add              map[string]any `json:"add"`
		Hide             map[string]any `json:"hide"`
		MoveSheet        string         `json:"moveSheet"`
		Move             map[string]any `json:"move"`
		ProjectOver      string         `json:"projectOver"`
		BackToShelf      bool           `json:"backToShelf"`
		Closed           int            `json:"closed"`
		AgyAsksBefore    int            `json:"agyAsksBefore"`
		AgyAsksAfter     int            `json:"agyAsksAfter"`
		AgyRcPanelReason string         `json:"agyRcPanelReason"`
		AgyModels        []string       `json:"agyModels"`
		AgyEfforts       []string       `json:"agyEfforts"`
		AgySaved         map[string]any `json:"agySaved"`
		AgentsFolded     struct {
			foldSaid
			Tabs int `json:"tabs"`
		} `json:"agentsFolded"`
	}
	runFixtureServing(t, "groupsettings.html", phoneScreen, phonePointer, schemaAnswer(map[string]any{}), &got)

	if strings.Join(got.Tabs, "|") != "Claude|Codex|Gemini" || strings.Join(got.RosterAgents, "|") != "claude|codex|agy" {
		t.Errorf("group tabs = %v roster = %v, want Claude|Codex|Gemini", got.Tabs, got.RosterAgents)
	}
	if got.HasSetForAll {
		t.Error("group page still shows Set for all button")
	}
	if s := strings.Join(got.Sections, " "); !strings.HasPrefix(s, "projects found who agents life ") {
		t.Errorf("the group page reads its sections as %q: its projects and the directories found on disk stand first, above who works here and the launch settings", s)
	}
	if strings.Join(got.Rows, " ") != "alpha:2 custom beta: gamma:1 custom" {
		t.Errorf("project rows read %v", got.Rows)
	}
	if strings.Join(got.Nearby, " ") != "/srv/proj/delta /srv/proj/eps" {
		t.Errorf("nearby dirs = %v", got.Nearby)
	}
	if !strings.Contains(got.Danger, "Move its 3 projects to another group first") || !strings.Contains(got.Danger, "side") {
		t.Errorf("full group danger reads %q", got.Danger)
	}
	if got.Blocked != "the directory decides the account here: these 3 projects in /srv/proj stay personal" || !got.BackClears {
		t.Errorf("routed contour move reads %q, back clears=%v", got.Blocked, got.BackClears)
	}
	if got.Previews == 0 || got.CustomCount != "3 set here" {
		t.Errorf("group preview count=%d, customCount=%q", got.Previews, got.CustomCount)
	}
	if strings.Join(got.Order, " ") != "gamma alpha beta" || len(got.Saved) != 2 || got.SheetOnSave ||
		!strings.HasPrefix(got.Saved[0], "PATCH /api/groups/3 ") ||
		!strings.Contains(got.Saved[0], `"name":"house"`) ||
		!strings.Contains(got.Saved[0], `"effort":"max"`) ||
		!strings.Contains(got.Saved[0], `"codexPermissionMode":"acceptEdits"`) ||
		!strings.Contains(got.Saved[0], `"panelTools":false`) ||
		got.Saved[1] != `PUT /api/groups/3/projects/order {"ids":[13,11,12]}` {
		t.Errorf("group save sent %v (sheet=%v), order=%v", got.Saved, got.SheetOnSave, got.Order)
	}
	unset, _ := got.ResetSent["launchUnset"].([]any)
	unsetStr := make([]string, len(unset))
	for i, u := range unset {
		unsetStr[i], _ = u.(string)
	}
	slices.Sort(unsetStr)
	if !slices.Equal(unsetStr, []string{"codexPermissionMode", "effort", "panelTools"}) {
		t.Errorf("Reset all sent %v, want all three keys unset", got.ResetSent)
	}
	if body, _ := got.Add["body"].(map[string]any); got.Add["url"] != "/api/groups/3/projects" || body["path"] != "/srv/proj/delta" {
		t.Errorf("adding nearby dir sent %v", got.Add)
	}
	if body, _ := got.Hide["body"].(map[string]any); got.Hide["url"] != "/api/disk/hidden" || body["path"] != "/srv/proj/eps" {
		t.Errorf("hiding nearby dir sent %v", got.Hide)
	}
	if body, _ := got.Move["body"].(map[string]any); got.Move["url"] != "/api/groups/3/move" || body["to"] != float64(5) ||
		!strings.Contains(got.MoveSheet, `onto group "side"`) {
		t.Errorf("moving group projects: sheet %q, sent %v", got.MoveSheet, got.Move)
	}
	if got.ProjectOver != "alpha" || !got.BackToShelf || got.Closed != 0 {
		t.Errorf("project over group read %q, back=%v, closed=%d", got.ProjectOver, got.BackToShelf, got.Closed)
	}
	if got.AgyAsksBefore != 0 || got.AgyAsksAfter != 1 || got.AgyRcPanelReason != "Terminal mode only" {
		t.Errorf("group Gemini: asks=%d->%d rcReason=%q", got.AgyAsksBefore, got.AgyAsksAfter, got.AgyRcPanelReason)
	}
	if strings.Join(got.AgyModels, "|") != "Gemini 4 Pro|Gemini 4 Neon|Leave it to Gemini" || strings.Join(got.AgyEfforts, "|") != "Low|High" {
		t.Errorf("group Gemini models=%v efforts=%v", got.AgyModels, got.AgyEfforts)
	}
	wantAgy := map[string]any{"launchSet": map[string]any{
		"agyModel": "gemini-4-neon", "agyEffort": "high", "agyPermissionMode": "plan",
		"agyTransport": "tmux", "agyRemoteControl": true,
	}}
	if !reflect.DeepEqual(got.AgySaved, wantAgy) {
		t.Errorf("group Gemini save sent %v, want %v", got.AgySaved, wantAgy)
	}
	if f := got.AgentsFolded; f.Open != "false" || f.Tabs != 0 || !f.Dot {
		t.Errorf("the agents' section folded over Claude with Codex edited stands open=%s with %d tabs shown, marked %v",
			f.Open, f.Tabs, f.Dot)
	}
}

// Where the router does not pick the account by directory, another contour is
// a move the page explains and sends through its sheet with consent.
func TestAGroupMovesToAnotherContourWhereNothingRoutes(t *testing.T) {
	var got struct {
		Said  string         `json:"said"`
		Bar   string         `json:"bar"`
		Sheet string         `json:"sheet"`
		Sent  map[string]any `json:"sent"`
	}
	serve := schemaAnswer(map[string]any{})
	serve["/mode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("free")) })
	runFixtureServing(t, "groupsettings.html", phoneScreen, phonePointer, serve, &got)
	if got.Said != "3 projects start under work: its token, limits, archive. 1 of them have Remote Control on — work has no bridge" || got.Bar != "1 change" {
		t.Errorf("another contour reads %q, the bar %q", got.Said, got.Bar)
	}
	body, _ := got.Sent["body"].(map[string]any)
	if !strings.Contains(got.Sheet, `moves to profile "work"`) || body["profileId"] != float64(9) || body["moveProfile"] != true {
		t.Errorf("the move's sheet %q sent %v", got.Sheet, got.Sent)
	}
}
