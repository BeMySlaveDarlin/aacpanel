package check

import (
	"slices"
	"strings"
	"testing"
)

type pluginSegShot struct {
	View    string `json:"view"`
	Tone    string `json:"tone"`
	Value   string `json:"value"`
	HasIcon bool   `json:"hasIcon"`
	Label   string `json:"label"`
}

type pluginChipItem struct {
	ID       string          `json:"id"`
	Tone     string          `json:"tone"`
	Text     string          `json:"text"`
	Segments []pluginSegShot `json:"segments"`
}

type pluginStripShot struct {
	ClassName   string           `json:"className"`
	ParentClass string           `json:"parentClass"`
	Prev        string           `json:"prev"`
	Next        string           `json:"next"`
	Items       []pluginChipItem `json:"items"`
}

type pluginRouteShot struct {
	Kind     string   `json:"kind"`
	Plugin   string   `json:"plugin"`
	View     string   `json:"view"`
	Title    string   `json:"title"`
	Where    string   `json:"where"`
	Empty    string   `json:"empty"`
	Rows     []string `json:"rows"`
	Tabs     []string `json:"tabs"`
	Selected string   `json:"selected"`
}

func checkPopulatedStrip(t *testing.T, strip *pluginStripShot) {
	t.Helper()
	if strip == nil {
		t.Fatal("plugin strip is absent when chips are returned")
	}
	if len(strip.Items) != 3 {
		t.Fatalf("plugin strip drew %d chips, want 3: %+v", len(strip.Items), strip.Items)
	}
	gh := strip.Items[0]
	if gh.ID != "github" || gh.Tone != "bad" || len(gh.Segments) != 3 {
		t.Fatalf("github chip = %+v, want id github, worst tone bad, and segments capped at 3", gh)
	}
	for _, word := range []string{"GitHub", "Servers", "VPN"} {
		for _, item := range strip.Items {
			if strings.Contains(item.Text, word) {
				t.Errorf("chip %q shows visible text %q; chips carry only icons and numbers", item.ID, item.Text)
			}
		}
	}
	wantGh := []pluginSegShot{
		{View: "prs", Tone: "idle", Value: "5", HasIcon: true, Label: "GitHub PRs: 5"},
		{View: "runs", Tone: "bad", Value: "2", HasIcon: true, Label: "GitHub CI/CD: 2 failed"},
		{View: "checks", Tone: "ok", Value: "1", HasIcon: true, Label: "GitHub checks: 1 ok"},
	}
	for i, w := range wantGh {
		if gh.Segments[i] != w {
			t.Errorf("github segment %d = %+v, want %+v", i, gh.Segments[i], w)
		}
	}
	srv := strip.Items[1]
	if srv.ID != "servers" || srv.Tone != "warn" || len(srv.Segments) != 1 || srv.Segments[0].View != "tiles" || srv.Segments[0].Tone != "warn" || srv.Segments[0].Value != "3/4" || !srv.Segments[0].HasIcon {
		t.Errorf("servers chip = %+v, want warn 3/4 tiles with icon", srv)
	}
	vpn := strip.Items[2]
	if vpn.ID != "vpn" || vpn.Tone != "ok" || len(vpn.Segments) != 1 || vpn.Segments[0].View != "status" || vpn.Segments[0].Tone != "ok" || vpn.Segments[0].Value != "1" || !vpn.Segments[0].HasIcon {
		t.Errorf("vpn chip = %+v, want ok 1 status with icon", vpn)
	}
}

func TestPhonePluginStripAndNavigation(t *testing.T) {
	var got struct {
		Error string `json:"error"`
		Empty struct {
			StripCount int      `json:"stripCount"`
			Actions    []string `json:"actions"`
			AlertDot   bool     `json:"alertDot"`
		} `json:"empty"`
		EmptyList struct {
			Route    *pluginRouteShot `json:"route"`
			NavCount int              `json:"navCount"`
		} `json:"emptyList"`
		Populated struct {
			Strip    *pluginStripShot `json:"strip"`
			Actions  []string         `json:"actions"`
			AlertDot bool             `json:"alertDot"`
		} `json:"populated"`
		RunsRoute struct {
			Route    *pluginRouteShot `json:"route"`
			NavCount int              `json:"navCount"`
		} `json:"runsRoute"`
		PrsRoute  *pluginRouteShot `json:"prsRoute"`
		ListRoute *pluginRouteShot `json:"listRoute"`
		Personal  struct {
			StripCount int  `json:"stripCount"`
			Actions    int  `json:"actions"`
			AlertDot   bool `json:"alertDot"`
		} `json:"personal"`
		HostTab struct {
			StripCount int `json:"stripCount"`
		} `json:"hostTab"`
		Cleared struct {
			StripCount int  `json:"stripCount"`
			AlertDot   bool `json:"alertDot"`
		} `json:"cleared"`
	}
	runFixture(t, "plugins.html", &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if got.Empty.StripCount != 0 || got.Empty.AlertDot {
		t.Errorf("empty source drew stripCount=%d alertDot=%v, want 0 and false", got.Empty.StripCount, got.Empty.AlertDot)
	}
	if !slices.Equal(got.Empty.Actions, []string{"Plugins", "Tasks", "Profile", "New session"}) {
		t.Errorf("phone actions = %v, want Plugins first before Tasks, Profile, New session", got.Empty.Actions)
	}
	if got.EmptyList.Route == nil || got.EmptyList.Route.Kind != "list" || got.EmptyList.Route.Title != "Plugins · Acme" || !strings.Contains(got.EmptyList.Route.Empty, "No plugins installed") || got.EmptyList.NavCount != 0 {
		t.Errorf("empty Plugins route = %+v", got.EmptyList)
	}

	checkPopulatedStrip(t, got.Populated.Strip)
	if got.Populated.Strip.ParentClass != "shell" || got.Populated.Strip.Next != "nav.tabs" {
		t.Errorf("phone strip placement = %+v, want inside .shell directly before nav.tabs", got.Populated.Strip)
	}
	if !got.Populated.AlertDot {
		t.Error("Plugins button lost its alert dot when a chip is bad")
	}

	if r := got.RunsRoute.Route; r == nil || r.Kind != "plugin" || r.Plugin != "github" || r.View != "runs" || r.Title != "GitHub" || r.Where != "Acme" || r.Selected != "runs" || !slices.Equal(r.Tabs, []string{"prs", "runs", "checks"}) || got.RunsRoute.NavCount != 0 {
		t.Errorf("tapping github runs opened %+v (navCount=%d)", r, got.RunsRoute.NavCount)
	}
	if r := got.PrsRoute; r == nil || r.View != "prs" || r.Selected != "prs" {
		t.Errorf("tapping github prs opened %+v", r)
	}
	if r := got.ListRoute; r == nil || r.Kind != "list" || !slices.Equal(r.Rows, []string{"GitHub", "Servers", "VPN"}) {
		t.Errorf("populated Plugins list = %+v", r)
	}
	if got.Personal.StripCount != 0 || got.Personal.Actions != 1 || got.Personal.AlertDot {
		t.Errorf("personal contour without plugins = %+v, want no strip, Plugins visible, no alert dot", got.Personal)
	}
	if got.HostTab.StripCount != 0 {
		t.Errorf("Host tab kept %d plugin strips", got.HostTab.StripCount)
	}
	if got.Cleared.StripCount != 0 || got.Cleared.AlertDot {
		t.Errorf("clearing chip source left stripCount=%d alertDot=%v", got.Cleared.StripCount, got.Cleared.AlertDot)
	}
}

func TestDesktopPluginStripAndNavigation(t *testing.T) {
	var got struct {
		Error string `json:"error"`
		Empty struct {
			StripCount int      `json:"stripCount"`
			HeadActs   []string `json:"headActs"`
			RailPanels []string `json:"railPanels"`
			AlertDot   bool     `json:"alertDot"`
		} `json:"empty"`
		EmptyRail struct {
			Route   *pluginRouteShot `json:"route"`
			Pressed string           `json:"pressed"`
		} `json:"emptyRail"`
		EmptyHead *pluginRouteShot `json:"emptyHead"`
		Populated struct {
			Strip    *pluginStripShot `json:"strip"`
			HeadActs []string         `json:"headActs"`
			AlertDot bool             `json:"alertDot"`
		} `json:"populated"`
		RunsRoute    *pluginRouteShot `json:"runsRoute"`
		PrsRoute     *pluginRouteShot `json:"prsRoute"`
		AfterSession struct {
			HasChat   bool `json:"hasChat"`
			HasPlugin bool `json:"hasPlugin"`
		} `json:"afterSession"`
		RailList   *pluginRouteShot `json:"railList"`
		RailClosed struct {
			HasChat bool `json:"hasChat"`
		} `json:"railClosed"`
		Personal struct {
			StripCount int      `json:"stripCount"`
			HeadActs   []string `json:"headActs"`
			RailPanels []string `json:"railPanels"`
			AlertDot   bool     `json:"alertDot"`
		} `json:"personal"`
		Containers struct {
			RailPanels []string `json:"railPanels"`
		} `json:"containers"`
		Cleared struct {
			StripCount int  `json:"stripCount"`
			AlertDot   bool `json:"alertDot"`
		} `json:"cleared"`
	}
	runWideFixture(t, "plugins.html", &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if got.Empty.StripCount != 0 || got.Empty.AlertDot {
		t.Errorf("empty desktop source drew stripCount=%d alertDot=%v", got.Empty.StripCount, got.Empty.AlertDot)
	}
	if !slices.Equal(got.Empty.HeadActs, []string{"Plugins", "Tasks", "Profile", "a new session in contour Acme"}) {
		t.Errorf("desktop contour actions = %v", got.Empty.HeadActs)
	}
	if !slices.Equal(got.Empty.RailPanels, []string{"Session archive", "Projects", "Plugins"}) {
		t.Errorf("desktop right rail panels = %v", got.Empty.RailPanels)
	}
	if got.EmptyRail.Route == nil || got.EmptyRail.Route.Kind != "list" || got.EmptyRail.Route.Title != "Plugins · Acme" || got.EmptyRail.Pressed != "true" {
		t.Errorf("desktop rail Plugins opened %+v", got.EmptyRail)
	}
	if got.EmptyHead == nil || got.EmptyHead.Kind != "list" || got.EmptyHead.Title != "Plugins · Acme" {
		t.Errorf("desktop contour Plugins opened %+v", got.EmptyHead)
	}

	checkPopulatedStrip(t, got.Populated.Strip)
	if !strings.Contains(got.Populated.Strip.ParentClass, "dklimhead") || got.Populated.Strip.Prev != "dkcontourrow" {
		t.Errorf("desktop strip placement = %+v, want inside .dkcontour.dklimhead directly after .dkcontourrow", got.Populated.Strip)
	}
	if !got.Populated.AlertDot {
		t.Error("desktop Plugins button lost its alert dot when a chip is bad")
	}

	if r := got.RunsRoute; r == nil || r.Kind != "plugin" || r.Plugin != "github" || r.View != "runs" || r.Title != "GitHub" || r.Selected != "runs" || !slices.Equal(r.Tabs, []string{"prs", "runs", "checks"}) {
		t.Errorf("desktop github runs route = %+v", r)
	}
	if r := got.PrsRoute; r == nil || r.View != "prs" || r.Selected != "prs" {
		t.Errorf("desktop github prs route = %+v", r)
	}
	if !got.AfterSession.HasChat || got.AfterSession.HasPlugin {
		t.Errorf("picking a session did not replace plugin stub: %+v", got.AfterSession)
	}
	if got.RailList == nil || got.RailList.Kind != "list" || !slices.Equal(got.RailList.Rows, []string{"GitHub", "Servers", "VPN"}) {
		t.Errorf("desktop rail Plugins over chat = %+v", got.RailList)
	}
	if !got.RailClosed.HasChat {
		t.Error("toggling rail Plugins again did not return to the chat")
	}
	if got.Personal.StripCount != 0 || got.Personal.AlertDot || !slices.Contains(got.Personal.HeadActs, "Plugins") || !slices.Contains(got.Personal.RailPanels, "Plugins") {
		t.Errorf("personal contour without plugins on desktop = %+v", got.Personal)
	}
	if slices.Contains(got.Containers.RailPanels, "Plugins") {
		t.Errorf("Containers section still showed Plugins in right rail: %v", got.Containers.RailPanels)
	}
	if got.Cleared.StripCount != 0 || got.Cleared.AlertDot {
		t.Errorf("clearing desktop chip source left stripCount=%d alertDot=%v", got.Cleared.StripCount, got.Cleared.AlertDot)
	}
}
