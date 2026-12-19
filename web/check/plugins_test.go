package check

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/plugin"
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
	if gh.ID != "inst-github-4" || gh.Tone != "bad" || len(strip.Items[0].Segments) != 3 {
		t.Fatalf("github chip = %+v, want id inst-github-4, worst tone bad, and segments capped at 3", gh)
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

	if r := got.RunsRoute.Route; r == nil || r.Kind != "plugin" || r.Plugin != "inst-github-4" || r.View != "runs" || r.Title != "GitHub" || r.Where != "Acme" || r.Selected != "runs" || !slices.Equal(r.Tabs, []string{"prs", "runs"}) || got.RunsRoute.NavCount != 0 {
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

	if r := got.RunsRoute; r == nil || r.Kind != "plugin" || r.Plugin != "inst-github-4" || r.View != "runs" || r.Title != "GitHub" || r.Selected != "runs" || !slices.Equal(r.Tabs, []string{"prs", "runs"}) {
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

func TestPluginMockDataMatchesSchemas(t *testing.T) {
	var got struct {
		Error     string `json:"error"`
		Manifests []struct {
			Instance string          `json:"instance"`
			Data     json.RawMessage `json:"data"`
		} `json:"manifests"`
		Chips []struct {
			Instance string          `json:"instance"`
			Data     json.RawMessage `json:"data"`
		} `json:"chips"`
		Views []struct {
			Instance string          `json:"instance"`
			View     string          `json:"view"`
			Kind     string          `json:"kind"`
			Data     json.RawMessage `json:"data"`
		} `json:"views"`
	}
	runFixture(t, "plugins_schemas.html", &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if len(got.Manifests) == 0 || len(got.Chips) == 0 || len(got.Views) == 0 {
		t.Fatalf("empty mock payload slices: manifests=%d chips=%d views=%d", len(got.Manifests), len(got.Chips), len(got.Views))
	}
	for _, m := range got.Manifests {
		if _, err := plugin.ParseManifest(m.Data); err != nil {
			t.Errorf("manifest %s failed schema validation: %v", m.Instance, err)
		}
	}
	for _, c := range got.Chips {
		if err := plugin.ValidateView(plugin.KindChip, c.Data); err != nil {
			t.Errorf("chip %s failed schema validation: %v", c.Instance, err)
		}
	}
	for _, v := range got.Views {
		if err := plugin.ValidateView(v.Kind, v.Data); err != nil {
			t.Errorf("view %s/%s (%s) failed schema validation: %v", v.Instance, v.View, v.Kind, err)
		}
	}
}

type pluginActionPost struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Params struct {
		Tool    string         `json:"tool"`
		Args    map[string]any `json:"args"`
		Confirm string         `json:"confirm"`
	} `json:"params"`
}

type pluginReqShot struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type pluginViewsShot struct {
	Error                string   `json:"error"`
	InitialView          string   `json:"initialView"`
	PrRows               []string `json:"prRows"`
	Tabs                 []string `json:"tabs"`
	HasModal             bool     `json:"hasModal"`
	AssignSchemaForm     string   `json:"assignSchemaForm"`
	RunsView             string   `json:"runsView"`
	RunRows              []string `json:"runRows"`
	RerunSchemaForm      string   `json:"rerunSchemaForm"`
	PhoneOverviewVisible bool     `json:"phoneOverviewVisible"`
	PrDetail             struct {
		View     string `json:"view"`
		Title    string `json:"title"`
		HasModal bool   `json:"hasModal"`
		HasBack  bool   `json:"hasBack"`
		Layout   string `json:"layout"`
	} `json:"prDetail"`
	Threads struct {
		HasSnippet          bool   `json:"hasSnippet"`
		ReplyCountT1        int    `json:"replyCountT1"`
		T4InitiallyResolved bool   `json:"t4InitiallyResolved"`
		T4ExpandedBody      string `json:"t4ExpandedBody"`
		T4ExpandedReplies   int    `json:"t4ExpandedReplies"`
	} `json:"threads"`
	Diff struct {
		Files          int `json:"files"`
		HasPlusButtons int `json:"hasPlusButtons"`
		HasLines       int `json:"hasLines"`
	} `json:"diff"`
	ApproveSchemaForm     string `json:"approveSchemaForm"`
	MergeSchemaForm       string `json:"mergeSchemaForm"`
	MergeHasDangerConfirm bool   `json:"mergeHasDangerConfirm"`
	MergeBlockedCount     int    `json:"mergeBlockedCount"`
	RunDetail             struct {
		GraphMode            string   `json:"graphMode"`
		HasCanvas            bool     `json:"hasCanvas"`
		InitialSelectedJob   string   `json:"initialSelectedJob"`
		InitialSteps         []string `json:"initialSteps"`
		HasLogLink           bool     `json:"hasLogLink"`
		AfterSelectLintSteps []string `json:"afterSelectLintSteps"`
		ListModeHasGraph     bool     `json:"listModeHasGraph"`
		ListModeRows         int      `json:"listModeRows"`
	} `json:"runDetail"`
	ReturnedToPrList bool `json:"returnedToPrList"`
	GitLab           struct {
		Stages        []string `json:"stages"`
		SelectedSteps []string `json:"selectedSteps"`
	} `json:"gitlab"`
	NeedsSecret      string             `json:"needsSecret"`
	ActionPosts      []pluginActionPost `json:"actionPosts"`
	ViewRequests     []pluginReqShot    `json:"viewRequests"`
	InstanceRequests []pluginReqShot    `json:"instanceRequests"`
}

func checkPluginViewsFlow(t *testing.T, got *pluginViewsShot, wide bool) {
	t.Helper()
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if got.InitialView != "prs" || !slices.Equal(got.Tabs, []string{"prs", "runs"}) || len(got.PrRows) != 5 || got.HasModal {
		t.Fatalf("initial PR tab = view:%q tabs:%v rows:%v modal:%v", got.InitialView, got.Tabs, got.PrRows, got.HasModal)
	}
	if got.AssignSchemaForm != "true" {
		t.Errorf("assign_reviewer missing required reviewer did not render inputSchema form: %q", got.AssignSchemaForm)
	}
	if got.RunsView != "runs" || len(got.RunRows) != 4 {
		t.Errorf("CI/CD tab switch failed: view=%q rows=%v", got.RunsView, got.RunRows)
	}
	if got.RerunSchemaForm != "false" {
		t.Errorf("rerun_ci with complete required args unexpectedly showed schema form: %q", got.RerunSchemaForm)
	}
	wantLayout := "phone-b"
	if wide {
		wantLayout = "desktop-split"
	}
	if got.PrDetail.View != "pr_detail" || !strings.Contains(got.PrDetail.Title, "OAuth PKCE") || got.PrDetail.HasModal || !got.PrDetail.HasBack || got.PrDetail.Layout != wantLayout {
		t.Errorf("PR detail = %+v, want layout %q standalone with back button", got.PrDetail, wantLayout)
	}
	if !wide && !got.PhoneOverviewVisible {
		t.Error("phone PR detail did not start on Overview subtab")
	}
	if !got.Threads.HasSnippet || got.Threads.ReplyCountT1 != 1 || !got.Threads.T4InitiallyResolved || !strings.Contains(got.Threads.T4ExpandedBody, "ConstantTimeCompare") || got.Threads.T4ExpandedReplies != 1 {
		t.Errorf("threads state mismatch: %+v", got.Threads)
	}
	if got.Diff.Files != 3 || got.Diff.HasLines == 0 || got.Diff.HasPlusButtons != 0 {
		t.Errorf("read-only diff mismatch: %+v (want 3 files, lines > 0, zero + buttons)", got.Diff)
	}
	if got.ApproveSchemaForm != "false" {
		t.Errorf("review_pr Approve unexpectedly opened schema form: %q", got.ApproveSchemaForm)
	}
	if got.MergeSchemaForm != "true" || !got.MergeHasDangerConfirm || got.MergeBlockedCount != 4 {
		t.Errorf("merge_pr danger+schema gate mismatch: schema=%q dangerInput=%v blockedCount=%d", got.MergeSchemaForm, got.MergeHasDangerConfirm, got.MergeBlockedCount)
	}

	if len(got.ActionPosts) != 5 {
		t.Fatalf("expected 5 POST /api/actions calls, got %d: %+v", len(got.ActionPosts), got.ActionPosts)
	}
	assign := got.ActionPosts[0]
	if assign.Kind != "plugin.action" || assign.Target != "inst-github-4" || assign.Params.Tool != "assign_reviewer" || assign.Params.Args["reviewer"] != "maria" {
		t.Errorf("assign_reviewer payload = %+v", assign)
	}
	rerun := got.ActionPosts[1]
	if rerun.Kind != "plugin.action" || rerun.Target != "inst-github-4" || rerun.Params.Tool != "rerun_ci" || rerun.Params.Args["runId"] != float64(9821) {
		t.Errorf("rerun_ci payload = %+v", rerun)
	}
	approve := got.ActionPosts[2]
	if approve.Kind != "plugin.action" || approve.Target != "inst-github-4" || approve.Params.Tool != "review_pr" || approve.Params.Args["event"] != "APPROVE" || approve.Params.Args["body"] != "Looks good after clock fix" {
		t.Errorf("approve payload = %+v", approve)
	}
	rc := got.ActionPosts[3]
	if rc.Kind != "plugin.action" || rc.Target != "inst-github-4" || rc.Params.Tool != "review_pr" || rc.Params.Args["event"] != "REQUEST_CHANGES" || rc.Params.Args["body"] != "Fix flaky clock test" {
		t.Errorf("request changes payload = %+v", rc)
	}
	merge := got.ActionPosts[4]
	if merge.Kind != "plugin.action" || merge.Target != "inst-github-4" || merge.Params.Tool != "merge_pr" || merge.Params.Args["method"] != "squash" || merge.Params.Confirm != "Merge PR" {
		t.Errorf("merge payload = %+v", merge)
	}

	wantGraphMode := "vertical"
	if wide {
		wantGraphMode = "horizontal"
	}
	if got.RunDetail.GraphMode != wantGraphMode || !got.RunDetail.HasCanvas || got.RunDetail.InitialSelectedJob != "test-auth" || len(got.RunDetail.InitialSteps) != 3 || !got.RunDetail.HasLogLink {
		t.Errorf("run detail graph = %+v, want mode %q with canvas, test-auth 3 steps, log link", got.RunDetail, wantGraphMode)
	}
	if len(got.RunDetail.AfterSelectLintSteps) != 2 || !strings.Contains(got.RunDetail.AfterSelectLintSteps[0], "go vet") {
		t.Errorf("selecting lint node showed steps %v", got.RunDetail.AfterSelectLintSteps)
	}
	if got.RunDetail.ListModeHasGraph || got.RunDetail.ListModeRows != 6 {
		t.Errorf("pipeline list mode mismatch: hasGraph=%v rows=%d", got.RunDetail.ListModeHasGraph, got.RunDetail.ListModeRows)
	}
	if !got.ReturnedToPrList {
		t.Error("did not return from run -> PR -> PR list via back controls")
	}
	if !slices.Equal(got.GitLab.Stages, []string{"build", "test", "deploy"}) || len(got.GitLab.SelectedSteps) != 1 || !strings.Contains(got.GitLab.SelectedSteps[0], "vitest") {
		t.Errorf("gitlab stages pipeline = %+v", got.GitLab)
	}
	if !strings.Contains(got.NeedsSecret, "github_token") {
		t.Errorf("needs_secret state did not list missing secret github_token: %q", got.NeedsSecret)
	}
	if !slices.ContainsFunc(got.InstanceRequests, func(r pluginReqShot) bool { return r.Method == "GET" && strings.Contains(r.Path, "profileId=4") }) {
		t.Errorf("did not call GET /api/plugins/instances?profileId=4: %+v", got.InstanceRequests)
	}
	if !slices.ContainsFunc(got.ViewRequests, func(r pluginReqShot) bool { return r.Method == "GET" && strings.HasSuffix(r.Path, "/views/prs") }) {
		t.Errorf("did not call GET .../views/prs: %+v", got.ViewRequests)
	}
	if !slices.ContainsFunc(got.ViewRequests, func(r pluginReqShot) bool { return r.Method == "POST" && strings.HasSuffix(r.Path, "/views/pr_detail") }) {
		t.Errorf("did not call POST .../views/pr_detail with args: %+v", got.ViewRequests)
	}
}

func TestPluginPageViewsAndActionsPhone(t *testing.T) {
	var got pluginViewsShot
	runFixture(t, "plugins_views.html", &got)
	checkPluginViewsFlow(t, &got, false)
}

func TestPluginPageViewsAndActionsDesktop(t *testing.T) {
	var got pluginViewsShot
	runWideFixture(t, "plugins_views.html", &got)
	checkPluginViewsFlow(t, &got, true)
}
