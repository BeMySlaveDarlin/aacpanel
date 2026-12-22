package check

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

type pluginLiveChipShot struct {
	ListRetries         int    `json:"listRetries"`
	PlaceholderText     string `json:"placeholderText"`
	ResolvedVal         string `json:"resolvedVal"`
	ResolvedPlaceholder bool   `json:"resolvedPlaceholder"`
	StaleVal            string `json:"staleVal"`
	StaleTone           string `json:"staleTone"`
	ListsDuringHidden   int    `json:"listsDuringHidden"`
	PostsDuringHidden   int    `json:"postsDuringHidden"`
	VisibleVal          string `json:"visibleVal"`
	PostsDuringHush     int    `json:"postsDuringHush"`
	PostsAfterUnhush    int    `json:"postsAfterUnhush"`
}

func checkLiveChips(t *testing.T, l *pluginLiveChipShot) {
	t.Helper()
	if l.ListRetries < 2 {
		t.Errorf("failed contour instance list was not retried: listRetries=%d", l.ListRetries)
	}
	if l.PlaceholderText != "—" {
		t.Errorf("instance with chip:null placeholder = %q, want %q", l.PlaceholderText, "—")
	}
	if l.ResolvedVal != "3" || l.ResolvedPlaceholder {
		t.Errorf("POST /chip did not replace placeholder with live segments: val=%q placeholder=%v", l.ResolvedVal, l.ResolvedPlaceholder)
	}
	if l.StaleVal != "7" || l.StaleTone != "warn" {
		t.Errorf("stale chip.updatedAt was not refreshed: val=%q tone=%q", l.StaleVal, l.StaleTone)
	}
	if l.ListsDuringHidden != 0 || l.PostsDuringHidden != 0 {
		t.Errorf("hidden tab sent plugin requests: lists=%d posts=%d", l.ListsDuringHidden, l.PostsDuringHidden)
	}
	if l.VisibleVal != "4" {
		t.Errorf("returning to visible tab did not catch up chip: %q", l.VisibleVal)
	}
	if l.PostsDuringHush != 0 || l.PostsAfterUnhush != 1 {
		t.Errorf("api.hush() did not hold plugin chip request: during=%d after=%d", l.PostsDuringHush, l.PostsAfterUnhush)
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
		Live pluginLiveChipShot `json:"live"`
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
	checkLiveChips(t, &got.Live)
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
		Live pluginLiveChipShot `json:"live"`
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
	checkLiveChips(t, &got.Live)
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
	NeedsSecret string `json:"needsSecret"`
	Cache       struct {
		RunsPrefetchedBeforeClick bool    `json:"runsPrefetchedBeforeClick"`
		RunsSawLoading            bool    `json:"runsSawLoading"`
		RunsSwitchMs              float64 `json:"runsSwitchMs"`
		RunsReqCountAfterSwitch   int     `json:"runsReqCountAfterSwitch"`
		PrReturnSawLoading        bool    `json:"prReturnSawLoading"`
		PrReturnMs                float64 `json:"prReturnMs"`
		PrReqsOnReturn            int     `json:"prReqsOnReturn"`
		SawRefreshingIndicator    bool    `json:"sawRefreshingIndicator"`
		ErrBannerText             string  `json:"errBannerText"`
		DataKeptOnError           bool    `json:"dataKeptOnError"`
		SawLoadingOnError         bool    `json:"sawLoadingOnError"`
		RetryClearedError         bool    `json:"retryClearedError"`
		DetailPreviewMs           float64 `json:"detailPreviewMs"`
		DetailPreviewTitle        string  `json:"detailPreviewTitle"`
		DetailPreviewText         string  `json:"detailPreviewText"`
		DetailPreviewRefreshing   bool    `json:"detailPreviewRefreshing"`
		DetailPreviewSawLoading   bool    `json:"detailPreviewSawLoading"`
		DetailFullLoaded          bool    `json:"detailFullLoaded"`
		ActionBackMs              float64 `json:"actionBackMs"`
		ActionBackSawLoading      bool    `json:"actionBackSawLoading"`
		ActionBackSawRefreshing   bool    `json:"actionBackSawRefreshing"`
		ActionBackImmediateRow    string  `json:"actionBackImmediateRow"`
		ActionBackUpdatedRow      string  `json:"actionBackUpdatedRow"`
		ActionBackPrReqs          int     `json:"actionBackPrReqs"`
	} `json:"cache"`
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

	if len(got.ActionPosts) != 6 {
		t.Fatalf("expected 6 POST /api/actions calls, got %d: %+v", len(got.ActionPosts), got.ActionPosts)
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
	postApprove := got.ActionPosts[5]
	if postApprove.Kind != "plugin.action" || postApprove.Target != "inst-github-4" || postApprove.Params.Tool != "review_pr" || postApprove.Params.Args["event"] != "APPROVE" {
		t.Errorf("post-action approve payload = %+v", postApprove)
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
	c := got.Cache
	if !c.RunsPrefetchedBeforeClick || c.RunsSawLoading || c.RunsSwitchMs >= 100 || c.RunsReqCountAfterSwitch != 1 {
		t.Errorf("sibling tab prefetch failed: %+v", c)
	}
	if c.PrReturnSawLoading || c.PrReturnMs >= 100 || c.PrReqsOnReturn != 0 {
		t.Errorf("cached PR tab return failed: %+v", c)
	}
	if !c.SawRefreshingIndicator || !c.DataKeptOnError || c.SawLoadingOnError ||
		!strings.Contains(c.ErrBannerText, "Couldn't refresh") || !strings.Contains(c.ErrBannerText, "upstream timeout") ||
		!c.RetryClearedError {
		t.Errorf("background refresh error handling failed: %+v", c)
	}
	if c.DetailPreviewMs >= 100 || c.DetailPreviewSawLoading || !c.DetailPreviewRefreshing ||
		!strings.Contains(c.DetailPreviewTitle, "OAuth PKCE token refresh") ||
		!strings.Contains(c.DetailPreviewText, "feat/oauth-refresh") ||
		!strings.Contains(c.DetailPreviewText, "Changes requested") ||
		!c.DetailFullLoaded {
		t.Errorf("instant detail preview failed: %+v", c)
	}
	if c.ActionBackMs >= 100 || c.ActionBackSawLoading || !c.ActionBackSawRefreshing ||
		!strings.Contains(c.ActionBackImmediateRow, "Changes requested") ||
		!strings.Contains(c.ActionBackUpdatedRow, "Approved after review") ||
		c.ActionBackPrReqs != 1 {
		t.Errorf("post-action stale view refresh failed: %+v", c)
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

// boardDragView is what a board shows around a drag: the active column, its
// ring and the column under a point (a phone reads all three, a desktop the
// column under the pointer), and what it draws of its empty columns.
type boardDragView struct {
	Col   string   `json:"col"`
	Ring  string   `json:"ring"`
	Pane  string   `json:"pane"`
	Empty []string `json:"empty"`
}

type pluginPartBShot struct {
	Error      string `json:"error"`
	FaultChips []struct {
		ID    string `json:"id"`
		Fault string `json:"fault"`
		Tone  string `json:"tone"`
	} `json:"faultChips"`
	BoardLayout string   `json:"boardLayout"`
	InitialCols int      `json:"initialCols"`
	RestEmpty   []string `json:"restEmpty"`
	EmptyBoard  struct {
		Text      string `json:"text"`
		Drawn     int    `json:"drawn"`
		FilterBar bool   `json:"filterBar"`
	} `json:"emptyBoard"`
	PhoneSwitchedCol string `json:"phoneSwitchedCol"`
	BoardStories     struct {
		PhoneHasNav                bool          `json:"phoneHasNav"`
		PhoneHasDots               bool          `json:"phoneHasDots"`
		PhoneHasHandle             bool          `json:"phoneHasHandle"`
		PhoneHasColHead            bool          `json:"phoneHasColHead"`
		PhoneHasMoveHint           bool          `json:"phoneHasMoveHint"`
		PhoneScrollCol             string        `json:"phoneScrollCol"`
		PhoneScrollTabSelected     string        `json:"phoneScrollTabSelected"`
		PhoneScrollOtherSelected   string        `json:"phoneScrollOtherSelected"`
		IdleTouchPrevented         bool          `json:"idleTouchPrevented"`
		DragTouchPrevented         bool          `json:"dragTouchPrevented"`
		DragLocked                 bool          `json:"dragLocked"`
		PhoneShortBottomInPager    bool          `json:"phoneShortBottomInPager"`
		PhoneShortScrollCol        string        `json:"phoneShortScrollCol"`
		PhoneDragView              boardDragView `json:"phoneDragView"`
		PhoneCancelView            boardDragView `json:"phoneCancelView"`
		PhoneEmptiedView           boardDragView `json:"phoneEmptiedView"`
		PhoneEmptiedDragView       boardDragView `json:"phoneEmptiedDragView"`
		DeskNativeDragEmpty        []string      `json:"deskNativeDragEmpty"`
		DeskNativeEndEmpty         []string      `json:"deskNativeEndEmpty"`
		DeskDragView               boardDragView `json:"deskDragView"`
		DeskCancelView             boardDragView `json:"deskCancelView"`
		PhoneEdgeHintVisible       bool          `json:"phoneEdgeHintVisible"`
		PhoneEdgeHintCleared       bool          `json:"phoneEdgeHintCleared"`
		PhoneEdgeFirstCol          string        `json:"phoneEdgeFirstCol"`
		PhoneEdgeSecondCol         string        `json:"phoneEdgeSecondCol"`
		PhoneEdgeAfterCol          string        `json:"phoneEdgeAfterCol"`
		DesktopHasHandle           bool          `json:"desktopHasHandle"`
		DesktopWheelScrollLeft     float64       `json:"desktopWheelScrollLeft"`
		DesktopCardWheelScrollLeft float64       `json:"desktopCardWheelScrollLeft"`
		DesktopDragEdgeScrollLeft  float64       `json:"desktopDragEdgeScrollLeft"`
	} `json:"boardStories"`
	BoardFilters struct {
		BoardNoFilterBar      bool `json:"boardNoFilterBar"`
		NormalFormHidesPreset bool `json:"normalFormHidesPreset"`
	} `json:"boardFilters"`
	FilterBar           filterBarShot `json:"filterBar"`
	DirectMoveSheetOpen bool          `json:"directMoveSheetOpen"`
	MoveBlockedCount    int           `json:"moveBlockedCount"`
	NeedsFlow           struct {
		BoardCancelExtraPosts     int      `json:"boardCancelExtraPosts"`
		BoardCancelExtraRefreshes int      `json:"boardCancelExtraRefreshes"`
		BoardNeedsEmptyBlocked    int      `json:"boardNeedsEmptyBlocked"`
		DragEmpty                 []string `json:"dragEmpty"`
		SheetEmpty                []string `json:"sheetEmpty"`
		CancelEmpty               []string `json:"cancelEmpty"`
		AnsweredEmpty             []string `json:"answeredEmpty"`
		CardCancelExtraPosts      int      `json:"cardCancelExtraPosts"`
		CardCancelExtraRefreshes  int      `json:"cardCancelExtraRefreshes"`
		CardNeedsEmptyBlocked     int      `json:"cardNeedsEmptyBlocked"`
	} `json:"needsFlow"`
	TaskTitle string `json:"taskTitle"`
	TileCount int    `json:"tileCount"`
	ListRows  []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"listRows"`
	HasScopeSwitcher         bool `json:"hasScopeSwitcher"`
	SecretLeakedInHtml       bool `json:"secretLeakedInHtml"`
	SecretLeakedInInput      bool `json:"secretLeakedInInput"`
	InstallHasHost           bool `json:"installHasHost"`
	InstallHasNetworkSetting bool `json:"installHasNetworkSetting"`
	EmptyNetHasSetting       bool `json:"emptyNetHasSetting"`
	EmptyNetHasNone          bool `json:"emptyNetHasNone"`
	InstallHasDanger         bool `json:"installHasDanger"`
	UpdateHasDiffHost        bool `json:"updateHasDiffHost"`
	UpdateHasStillRunning    bool `json:"updateHasStillRunning"`
	NeedsUpdateOpenedReview  bool `json:"needsUpdateOpenedReview"`
	HostAttach               struct {
		GithubHasAdd        bool   `json:"githubHasAdd"`
		GithubInstalledText string `json:"githubInstalledText"`
		Staging409Err       string `json:"staging409Err"`
		PathErrAfter409     bool   `json:"pathErrAfter409"`
		Staging500Err       string `json:"staging500Err"`
		PathErrAfter500     bool   `json:"pathErrAfter500"`
		SentryBusyText      string `json:"sentryBusyText"`
		SentryBusyDisabled  bool   `json:"sentryBusyDisabled"`
		SentryPostCount     int    `json:"sentryPostCount"`
		SentryToast         string `json:"sentryToast"`
		SentryBackToList    bool   `json:"sentryBackToList"`
	} `json:"hostAttach"`
	OptionsPicker struct {
		JiraHasManualStatuses      bool     `json:"jiraHasManualStatuses"`
		ReposFieldHasManual        bool     `json:"reposFieldHasManual"`
		DefaultRepoHasManual       bool     `json:"defaultRepoHasManual"`
		HasPlainLabelFilter        bool     `json:"hasPlainLabelFilter"`
		NeedsSecretText            string   `json:"needsSecretText"`
		ChipKeptOn422              bool     `json:"chipKeptOn422"`
		SecretFocused              bool     `json:"secretFocused"`
		ErrorText                  string   `json:"errorText"`
		EmptyHintText              string   `json:"emptyHintText"`
		ReposNote                  string   `json:"reposNote"`
		SuggestedBeforeRest        bool     `json:"suggestedBeforeRest"`
		SuggestedHasBadge          bool     `json:"suggestedHasBadge"`
		GroupTitles                []string `json:"groupTitles"`
		ArchivedDisabled           bool     `json:"archivedDisabled"`
		SelectedAfterArchivedClick int      `json:"selectedAfterArchivedClick"`
		SearchMatchValue           string   `json:"searchMatchValue"`
		SingleAutoClosed           bool     `json:"singleAutoClosed"`
		DefaultRepoChipCount       int      `json:"defaultRepoChipCount"`
		DefaultRepoOpenText        string   `json:"defaultRepoOpenText"`
		DefaultRepoHasClear        bool     `json:"defaultRepoHasClear"`
	} `json:"optionsPicker"`
	GitlabNetwork struct {
		FieldOrder              []string `json:"fieldOrder"`
		BaseUrlNeedsSecret      bool     `json:"baseUrlNeedsSecret"`
		ProjectsNeedsSecretText string   `json:"projectsNeedsSecretText"`
		BaseUrlChipCount        int      `json:"baseUrlChipCount"`
		BaseUrlOpenCount        int      `json:"baseUrlOpenCount"`
		BaseUrlOpenText         string   `json:"baseUrlOpenText"`
		BaseUrlHasClear         bool     `json:"baseUrlHasClear"`
		BaseUrlHintInitial      string   `json:"baseUrlHintInitial"`
		BaseUrlHintPicked       string   `json:"baseUrlHintPicked"`
		BaseUrlHintCleared      string   `json:"baseUrlHintCleared"`
	} `json:"gitlabNetwork"`
	DeepLink struct {
		ExplicitSearch         string `json:"explicitSearch"`
		ExplicitHasContour     bool   `json:"explicitHasContour"`
		ExplicitBackList       bool   `json:"explicitBackList"`
		PendingSearch          string `json:"pendingSearch"`
		PendingHistoryBackList bool   `json:"pendingHistoryBackList"`
		NoPendingOpenedList    bool   `json:"noPendingOpenedList"`
		NoPendingSearch        string `json:"noPendingSearch"`
		UnknownSearch          string `json:"unknownSearch"`
		UnknownError           string `json:"unknownError"`
		UnknownHasPathForm     bool   `json:"unknownHasPathForm"`
		UnknownBackList        bool   `json:"unknownBackList"`
		NoContourSearch        string `json:"noContourSearch"`
		NoContourClosedToMain  bool   `json:"noContourClosedToMain"`
	} `json:"deepLink"`
	ActionPosts    []pluginActionPost `json:"actionPosts"`
	PluginRequests []struct {
		Method string         `json:"method"`
		Path   string         `json:"path"`
		Body   map[string]any `json:"body"`
	} `json:"pluginRequests"`
}

func checkPluginPartBFlow(t *testing.T, got *pluginPartBShot, wide bool) {
	t.Helper()
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if len(got.FaultChips) != 3 {
		t.Fatalf("expected 3 fault chips when chip payload is null, got %+v", got.FaultChips)
	}
	for _, fc := range got.FaultChips {
		if fc.Tone != "bad" {
			t.Errorf("fault chip %+v must render with tone bad", fc)
		}
	}
	wantLayout := "phone"
	wantCols := 4
	if wide {
		wantLayout = "desktop"
	}
	if got.BoardLayout != wantLayout || got.InitialCols != wantCols {
		t.Errorf("board layout=%q cols=%d, want %q and %d", got.BoardLayout, got.InitialCols, wantLayout, wantCols)
	}
	// drawnOf is what a board draws of the given empty columns: a column, and
	// on a phone a ring as well.
	drawnOf := func(ids ...string) []string {
		out := []string{}
		for _, id := range ids {
			out = append(out, id+" col")
			if !wide {
				out = append(out, id+" ring")
			}
		}
		return out
	}
	if len(got.RestEmpty) != 0 {
		t.Errorf("board at rest drew its empty columns: %q", got.RestEmpty)
	}
	eb := got.EmptyBoard
	if eb.Text != "No cards" || eb.Drawn != 0 || !eb.FilterBar {
		t.Errorf("board with every column empty = %+v, want the empty state, no columns and the filter bar", eb)
	}
	bs := got.BoardStories
	if !wide {
		if bs.PhoneHasNav || bs.PhoneHasDots || bs.PhoneHasHandle || bs.PhoneHasColHead || bs.PhoneHasMoveHint {
			t.Errorf("phone board still renders removed controls: %+v", bs)
		}
		wantDrag := boardDragView{Col: "done", Ring: "done", Pane: "done", Empty: drawnOf("qa", "blocked")}
		if !reflect.DeepEqual(bs.PhoneDragView, wantDrag) {
			t.Errorf("phone board during a drag from Done = %+v, want %+v", bs.PhoneDragView, wantDrag)
		}
		wantCancel := boardDragView{Col: "done", Ring: "done", Pane: "done", Empty: []string{}}
		if !reflect.DeepEqual(bs.PhoneCancelView, wantCancel) {
			t.Errorf("phone board after the drag from Done was cancelled = %+v, want %+v", bs.PhoneCancelView, wantCancel)
		}
		wantEmptied := boardDragView{Col: "review", Ring: "review", Pane: "review", Empty: []string{}}
		if !reflect.DeepEqual(bs.PhoneEmptiedView, wantEmptied) {
			t.Errorf("phone board after its active Done was emptied = %+v, want %+v", bs.PhoneEmptiedView, wantEmptied)
		}
		wantEmptiedDrag := boardDragView{Col: "review", Ring: "review", Pane: "review", Empty: drawnOf("qa", "blocked")}
		if !reflect.DeepEqual(bs.PhoneEmptiedDragView, wantEmptiedDrag) {
			t.Errorf("phone board during a drag after Done was emptied = %+v, want %+v", bs.PhoneEmptiedDragView, wantEmptiedDrag)
		}
		if got.PhoneSwitchedCol != "in_progress" {
			t.Errorf("phone board column tab did not switch to in_progress: %q", got.PhoneSwitchedCol)
		}
		if bs.PhoneScrollCol != "review" || bs.PhoneScrollTabSelected != "true" || bs.PhoneScrollOtherSelected != "false" {
			t.Errorf("phone board scroll did not sync active column/tab: %+v", bs)
		}
		if bs.IdleTouchPrevented || !bs.DragTouchPrevented || !bs.DragLocked {
			t.Errorf("phone drag touch guard unexpected: %+v", bs)
		}
		if !bs.PhoneShortBottomInPager || bs.PhoneShortScrollCol != "review" {
			t.Errorf("phone short column pager height/scroll unexpected: bottomInPager=%v scrollCol=%q", bs.PhoneShortBottomInPager, bs.PhoneShortScrollCol)
		}
		if !bs.PhoneEdgeHintVisible || !bs.PhoneEdgeHintCleared || bs.PhoneEdgeFirstCol != "in_progress" || bs.PhoneEdgeSecondCol != "review" || bs.PhoneEdgeAfterCol != "review" {
			t.Errorf("phone continuous edge drag unexpected: %+v", bs)
		}
	} else {
		if !bs.DesktopHasHandle {
			t.Error("desktop board unexpectedly lost drag handles")
		}
		if bs.DesktopWheelScrollLeft <= 0 || bs.DesktopCardWheelScrollLeft != 0 {
			t.Errorf("desktop wheel scroll unexpected: headScrollLeft=%v cardScrollLeft=%v", bs.DesktopWheelScrollLeft, bs.DesktopCardWheelScrollLeft)
		}
		if bs.DesktopDragEdgeScrollLeft <= 0 {
			t.Errorf("desktop dragover edge auto-scroll did not scroll board: %v", bs.DesktopDragEdgeScrollLeft)
		}
		if !slices.Equal(bs.DeskNativeDragEmpty, drawnOf("qa", "blocked")) || len(bs.DeskNativeEndEmpty) != 0 {
			t.Errorf("desktop native drag drew empty columns %q, after its end %q; want both, then none", bs.DeskNativeDragEmpty, bs.DeskNativeEndEmpty)
		}
		wantDrag := boardDragView{Col: "done", Empty: drawnOf("qa", "blocked")}
		if !reflect.DeepEqual(bs.DeskDragView, wantDrag) {
			t.Errorf("desktop board during a drag from Done = %+v, want %+v", bs.DeskDragView, wantDrag)
		}
		wantCancel := boardDragView{Col: "done", Empty: []string{}}
		if !reflect.DeepEqual(bs.DeskCancelView, wantCancel) {
			t.Errorf("desktop board after the drag from Done was cancelled = %+v, want %+v", bs.DeskCancelView, wantCancel)
		}
	}
	if got.DirectMoveSheetOpen {
		t.Error("direct move without missing required fields unexpectedly opened a sheet")
	}
	if got.MoveBlockedCount != 0 {
		t.Errorf("move sheet submitted while required fields were empty: blockedCount=%d", got.MoveBlockedCount)
	}
	if !strings.Contains(got.TaskTitle, "Gradebook bulk export") {
		t.Errorf("clicking board card opened wrong detail title: %q", got.TaskTitle)
	}
	if got.TileCount != 4 {
		t.Errorf("expected 4 server tiles, got %d", got.TileCount)
	}
	bf := got.BoardFilters
	if !bf.BoardNoFilterBar {
		t.Error("board drew a filter bar although its answer had no filter block")
	}
	if !bf.NormalFormHidesPreset {
		t.Error("normal action form unexpectedly exposed preset cardId/columnId inputs")
	}
	checkFilterBar(t, &got.FilterBar, wide)
	wantActionPosts := 15
	if wide {
		wantActionPosts = 14
	}
	if len(got.ActionPosts) != wantActionPosts {
		t.Fatalf("expected %d POST /api/actions calls, got %d: %+v", wantActionPosts, len(got.ActionPosts), got.ActionPosts)
	}
	directMove := got.ActionPosts[0]
	if directMove.Target != "inst-jira-4" || directMove.Params.Tool != "move_card" ||
		directMove.Params.Args["cardId"] != "ACME-1248" || directMove.Params.Args["columnId"] != "review" {
		t.Errorf("direct move payload = %+v", directMove)
	}
	rest := got.ActionPosts[1:]
	if !wide {
		edgeMove := got.ActionPosts[1]
		if edgeMove.Target != "inst-jira-4" || edgeMove.Params.Tool != "move_card" ||
			edgeMove.Params.Args["cardId"] != "ACME-1251" || edgeMove.Params.Args["columnId"] != "review" {
			t.Errorf("edge move payload = %+v", edgeMove)
		}
		rest = got.ActionPosts[2:]
	}
	sheetMove := rest[0]
	if sheetMove.Target != "inst-jira-4" || sheetMove.Params.Tool != "move_card" ||
		sheetMove.Params.Args["cardId"] != "ACME-1234" || sheetMove.Params.Args["columnId"] != "done" ||
		sheetMove.Params.Args["resolution"] != "Fixed" || sheetMove.Params.Args["comment"] != "Shipped in release 42" {
		t.Errorf("sheet move payload = %+v", sheetMove)
	}
	nf := got.NeedsFlow
	if nf.BoardCancelExtraPosts != 0 || nf.BoardCancelExtraRefreshes != 0 || nf.BoardNeedsEmptyBlocked != 0 ||
		nf.CardCancelExtraPosts != 0 || nf.CardCancelExtraRefreshes != 0 || nf.CardNeedsEmptyBlocked != 0 {
		t.Errorf("needs sheet cancel/empty-submit guards failed: %+v", nf)
	}
	if !slices.Equal(nf.DragEmpty, drawnOf("qa", "blocked")) || !slices.Equal(nf.SheetEmpty, drawnOf("blocked")) ||
		len(nf.CancelEmpty) != 0 || len(nf.AnsweredEmpty) != 0 {
		t.Errorf("empty columns around the move to Blocked: drag %q, sheet %q, cancelled %q, answered %q; want both, Blocked, none, none",
			nf.DragEmpty, nf.SheetEmpty, nf.CancelEmpty, nf.AnsweredEmpty)
	}
	boardNeedsRetry := rest[3]
	boardNeedsFields, _ := boardNeedsRetry.Params.Args["fields"].(map[string]any)
	if boardNeedsRetry.Target != "inst-jira-4" || boardNeedsRetry.Params.Tool != "move_card" ||
		boardNeedsRetry.Params.Args["cardId"] != "ACME-1248" || boardNeedsRetry.Params.Args["columnId"] != "blocked" ||
		boardNeedsFields["resolution"] != "blocked_dep" || boardNeedsFields["delayDays"] != float64(2) ||
		boardNeedsFields["comment"] != "Need vendor API" {
		t.Errorf("board needs retry payload = %+v", boardNeedsRetry)
	}
	cardNeedsRetry := rest[6]
	cardNeedsFields, _ := cardNeedsRetry.Params.Args["fields"].(map[string]any)
	if cardNeedsRetry.Target != "inst-jira-4" || cardNeedsRetry.Params.Tool != "move_card" ||
		cardNeedsRetry.Params.Args["cardId"] != "ACME-1234" || cardNeedsRetry.Params.Args["columnId"] != "blocked" ||
		cardNeedsFields["resolution"] != "waiting_vendor" || cardNeedsFields["delayDays"] != float64(5) ||
		cardNeedsFields["comment"] != "Waiting" {
		t.Errorf("card needs retry payload = %+v", cardNeedsRetry)
	}
	rest = rest[6:]
	inWorkLeft := []string{"assignee = @me", "column = col-progress", "column = col-todo"}
	saveFilter := rest[1]
	_, savedHasID := saveFilter.Params.Args["id"]
	if saveFilter.Target != "inst-jira-4" || saveFilter.Params.Tool != "save_filter" || savedHasID ||
		saveFilter.Params.Args["view"] != "board" || saveFilter.Params.Args["name"] != "Urgent" || saveFilter.Params.Args["text"] != "" ||
		!slices.Equal(sentTokens(t, saveFilter.Params.Args["tokens"]), inWorkLeft) {
		t.Errorf("save_filter of the current set = %+v", saveFilter)
	}
	renameFilter := rest[2]
	if renameFilter.Target != "inst-jira-4" || renameFilter.Params.Tool != "save_filter" ||
		renameFilter.Params.Args["view"] != "board" || renameFilter.Params.Args["id"] != "f_new" ||
		renameFilter.Params.Args["name"] != "Urgent bugs" ||
		!slices.Equal(sentTokens(t, renameFilter.Params.Args["tokens"]), inWorkLeft) {
		t.Errorf("save_filter renaming a saved filter = %+v", renameFilter)
	}
	delFilter := rest[3]
	if delFilter.Target != "inst-jira-4" || delFilter.Params.Tool != "delete_filter" ||
		delFilter.Params.Args["view"] != "board" || delFilter.Params.Args["id"] != "f_new" ||
		delFilter.Params.Confirm != "delete_filter" {
		t.Errorf("delete_filter payload = %+v", delFilter)
	}
	restart := rest[4]
	if restart.Target != "inst-servers-4" || restart.Params.Tool != "restart_unit" ||
		restart.Params.Args["node"] != "worker-01" || restart.Params.Args["unit"] != "acme-worker.service" {
		t.Errorf("tiles restart_unit payload = %+v", restart)
	}
	vpnOff := rest[5]
	if vpnOff.Target != "inst-network-4" || vpnOff.Params.Tool != "vpn_disconnect" || vpnOff.Params.Args["iface"] != "wg0" {
		t.Errorf("toggle off payload = %+v", vpnOff)
	}
	tpOn := rest[6]
	if tpOn.Target != "inst-network-4" || tpOn.Params.Tool != "teleport_connect" || tpOn.Params.Args["cluster"] != "prod-k8s" {
		t.Errorf("toggle on payload = %+v", tpOn)
	}
	if len(got.ListRows) < 6 {
		t.Errorf("contour plugins list missing instances: %+v", got.ListRows)
	}
	if got.HasScopeSwitcher {
		t.Error("settings screen unexpectedly showed a Group/Project scope switcher")
	}
	if got.SecretLeakedInHtml || got.SecretLeakedInInput {
		t.Errorf("secret leaked back to DOM: html=%v input=%v", got.SecretLeakedInHtml, got.SecretLeakedInInput)
	}
	if !got.InstallHasHost || !got.InstallHasNetworkSetting || !got.InstallHasDanger || !got.UpdateHasDiffHost || !got.UpdateHasStillRunning || !got.NeedsUpdateOpenedReview {
		t.Errorf("review content missing: installHost=%v installNetSetting=%v installDanger=%v updateHost=%v stillRunning=%v needsUpdateOpened=%v",
			got.InstallHasHost, got.InstallHasNetworkSetting, got.InstallHasDanger, got.UpdateHasDiffHost, got.UpdateHasStillRunning, got.NeedsUpdateOpenedReview)
	}
	if !got.EmptyNetHasSetting || got.EmptyNetHasNone {
		t.Errorf("review with empty manifest.network failed: hasSetting=%v hasNone=%v", got.EmptyNetHasSetting, got.EmptyNetHasNone)
	}
	wantReq := func(method, path string, check func(map[string]any) bool) bool {
		return slices.ContainsFunc(got.PluginRequests, func(r struct {
			Method string         `json:"method"`
			Path   string         `json:"path"`
			Body   map[string]any `json:"body"`
		}) bool {
			return r.Method == method && r.Path == path && (check == nil || check(r.Body))
		})
	}
	if !wantReq("PATCH", "/api/plugins/instances/inst-jira-4", func(b map[string]any) bool {
		s, _ := b["settings"].(map[string]any)
		tp, _ := b["toolPolicy"].(map[string]any)
		pp, _ := b["pushPrefs"].(map[string]any)
		return s != nil && s["projectKey"] == "NORTH" &&
			b["exposeToAgents"] == false &&
			tp != nil && tp["move_card"] == "allow" &&
			pp != nil && pp["mentioned"] == true
	}) {
		t.Errorf("expected PATCH settings/policy/pushPrefs request not found: %+v", got.PluginRequests)
	}
	if !wantReq("PUT", "/api/plugins/instances/inst-jira-4/secrets/api_token", func(b map[string]any) bool {
		return b != nil && b["value"] == "super-secret-value-xyz-991"
	}) {
		t.Errorf("PUT secret request missing: %+v", got.PluginRequests)
	}
	if !wantReq("DELETE", "/api/plugins/instances/inst-jira-4/secrets/api_token", nil) {
		t.Errorf("DELETE secret request missing: %+v", got.PluginRequests)
	}
	if !wantReq("POST", "/api/plugins/install", func(b map[string]any) bool {
		return b != nil && b["path"] == "/srv/plugins/gitlab-plugin"
	}) {
		t.Errorf("POST install request missing: %+v", got.PluginRequests)
	}
	if !wantReq("POST", "/api/plugins/versions/11/approve", nil) {
		t.Errorf("POST approve request missing: %+v", got.PluginRequests)
	}
	if !wantReq("POST", "/api/plugins/versions/12/reject", nil) {
		t.Errorf("POST reject request missing: %+v", got.PluginRequests)
	}
	ha := got.HostAttach
	if ha.GithubHasAdd || !strings.Contains(ha.GithubInstalledText, "On Acme") {
		t.Errorf("already-installed host plugin row = %+v", ha)
	}
	if !strings.Contains(ha.Staging409Err, "already installed on contour") || ha.PathErrAfter409 {
		t.Errorf("409 attach error placement failed: %+v", ha)
	}
	if !strings.Contains(ha.Staging500Err, "executor failed to start plugin") || ha.PathErrAfter500 {
		t.Errorf("500 attach error placement failed: %+v", ha)
	}
	if ha.SentryBusyText != "Adding…" || !ha.SentryBusyDisabled || ha.SentryPostCount != 1 {
		t.Errorf("attach busy/double-tap guard failed: %+v", ha)
	}
	if ha.SentryToast != "Sentry added to Acme" || !ha.SentryBackToList {
		t.Errorf("post-attach settings redirect/toast/back failed: %+v", ha)
	}
	op := got.OptionsPicker
	if !op.JiraHasManualStatuses || !op.HasPlainLabelFilter {
		t.Errorf("plain settings fields without x-options changed unexpectedly: %+v", op)
	}
	if op.ReposFieldHasManual || op.DefaultRepoHasManual {
		t.Errorf("x-options field rendered a manual text input: %+v", op)
	}
	if !strings.Contains(op.NeedsSecretText, "Set the token first") || !op.ChipKeptOn422 || !op.SecretFocused {
		t.Errorf("422 needs_secret state failed: %+v", op)
	}
	if !strings.Contains(op.ErrorText, "github API rate limit exceeded") || !strings.Contains(op.EmptyHintText, "Leave empty to use git remotes from contour projects.") {
		t.Errorf("options error/empty hint failed: %+v", op)
	}
	if !strings.Contains(op.ReposNote, "Showing repositories accessible to your token") || !op.SuggestedBeforeRest || !op.SuggestedHasBadge {
		t.Errorf("options note/suggested ordering failed: %+v", op)
	}
	if !slices.Equal(op.GroupTitles, []string{"__suggested", "group:acme", "group:partner"}) {
		t.Errorf("options groups = %v, want [__suggested group:acme group:partner]", op.GroupTitles)
	}
	if !op.ArchivedDisabled || op.SelectedAfterArchivedClick != 0 {
		t.Errorf("unavailable option could be selected: disabled=%v selected=%d", op.ArchivedDisabled, op.SelectedAfterArchivedClick)
	}
	if op.SearchMatchValue != "acme/billing" || !op.SingleAutoClosed {
		t.Errorf("options search/single-select failed: %+v", op)
	}
	if !wide {
		if op.DefaultRepoChipCount != 0 || op.DefaultRepoOpenText != "acme/api" || !op.DefaultRepoHasClear {
			t.Errorf("phone single-select defaultRepo duplicated value: chipCount=%d openText=%q hasClear=%v",
				op.DefaultRepoChipCount, op.DefaultRepoOpenText, op.DefaultRepoHasClear)
		}
	} else {
		if op.DefaultRepoChipCount != 1 || op.DefaultRepoOpenText != "" || !op.DefaultRepoHasClear {
			t.Errorf("desktop single-select defaultRepo unexpected state: chipCount=%d openText=%q hasClear=%v",
				op.DefaultRepoChipCount, op.DefaultRepoOpenText, op.DefaultRepoHasClear)
		}
	}
	gn := got.GitlabNetwork
	if !slices.Equal(gn.FieldOrder, []string{"baseUrl", "projects"}) {
		t.Errorf("gitlab options field order = %v, want [baseUrl projects]", gn.FieldOrder)
	}
	if gn.BaseUrlNeedsSecret {
		t.Errorf("x-options field with secrets:false showed Set the token first: %+v", gn)
	}
	if !strings.Contains(gn.ProjectsNeedsSecretText, "Set the token first") {
		t.Errorf("normal x-options field did not show Set the token first during needs_secret: %+v", gn)
	}
	if !wide {
		if gn.BaseUrlChipCount != 0 || gn.BaseUrlOpenCount != 1 || gn.BaseUrlOpenText != "gitlab.acme.internal" || !gn.BaseUrlHasClear {
			t.Errorf("phone single-select baseUrl duplicated value: %+v", gn)
		}
	} else {
		if gn.BaseUrlChipCount != 1 || gn.BaseUrlOpenCount != 0 {
			t.Errorf("desktop single-select baseUrl unexpected state: %+v", gn)
		}
	}
	if gn.BaseUrlHintInitial != "The plugin connects to gitlab.acme.internal" ||
		gn.BaseUrlHintPicked != "The plugin connects to gitlab.partner.internal" ||
		gn.BaseUrlHintCleared != "Detected from contour remotes" {
		t.Errorf("x-network host hints unexpected: %+v", gn)
	}
	if !wantReq("PATCH", "/api/plugins/instances/inst-github-4", func(b map[string]any) bool {
		s, _ := b["settings"].(map[string]any)
		repos, _ := s["repos"].([]any)
		return s != nil && len(repos) == 2 && repos[0] == "acme/shop" && repos[1] == "acme/api" &&
			s["defaultRepo"] == "acme/api" && s["labelFilter"] == "priority"
	}) {
		t.Errorf("expected PATCH github settings with selected repos/defaultRepo/labelFilter not found: %+v", got.PluginRequests)
	}
	dl := got.DeepLink
	if dl.ExplicitSearch != "" || !dl.ExplicitHasContour || !dl.ExplicitBackList {
		t.Errorf("deep link explicit version failed: %+v", dl)
	}
	if dl.PendingSearch != "" || !dl.PendingHistoryBackList {
		t.Errorf("deep link pending version failed: %+v", dl)
	}
	if dl.NoPendingSearch != "" || !dl.NoPendingOpenedList {
		t.Errorf("deep link without pending version failed: %+v", dl)
	}
	if dl.UnknownSearch != "" || !strings.Contains(dl.UnknownError, "missing-plugin") || dl.UnknownHasPathForm || !dl.UnknownBackList {
		t.Errorf("deep link unknown plugin failed: %+v", dl)
	}
	if dl.NoContourSearch != "" || !dl.NoContourClosedToMain {
		t.Errorf("deep link without contour failed: %+v", dl)
	}
}

// filterBarShot is what the filter bar showed and sent on the board whose
// answer carries the filter block of YouGile's testdata.
type filterBarShot struct {
	Layout         string           `json:"layout"`
	Chips          []string         `json:"chips"`
	Pills          []string         `json:"pills"`
	HasSave        bool             `json:"hasSave"`
	Fields         []string         `json:"fields"`
	RecentRows     int              `json:"recentRows"`
	ColumnOps      []string         `json:"columnOps"`
	ColumnValues   []string         `json:"columnValues"`
	ApplyLabel     string           `json:"applyLabel"`
	SheetClosed    bool             `json:"sheetClosed"`
	SheetGone      bool             `json:"sheetGone"`
	DraftChip      string           `json:"draftChip"`
	DraftChipNot   string           `json:"draftChipNot"`
	OpChips        []string         `json:"opChips"`
	NoneChips      []string         `json:"noneChips"`
	AliceChips     []string         `json:"aliceChips"`
	ColumnChips    []string         `json:"columnChips"`
	AssigneeRows   []string         `json:"assigneeRows"`
	AssigneeChips  []string         `json:"assigneeChips"`
	BackspaceChips []string         `json:"backspaceChips"`
	EscClosed      bool             `json:"escClosed"`
	TextChips      []string         `json:"textChips"`
	RemovedChips   []string         `json:"removedChips"`
	RecentChips    []string         `json:"recentChips"`
	RecentClosed   bool             `json:"recentClosed"`
	PillPills      []string         `json:"pillPills"`
	PillChips      []string         `json:"pillChips"`
	ChangedPills   []string         `json:"changedPills"`
	NameFocused    bool             `json:"nameFocused"`
	SavedPills     []string         `json:"savedPills"`
	BuiltinEdit    bool             `json:"builtinEdit"`
	RenameStart    string           `json:"renameStart"`
	DeleteBlocked  int              `json:"deleteBlocked"`
	DeletedPills   []string         `json:"deletedPills"`
	ClearedChips   []string         `json:"clearedChips"`
	Posts          []map[string]any `json:"posts"`
	ValueAsks      []struct {
		Field       string  `json:"field"`
		Q           string  `json:"q"`
		HasQ        bool    `json:"hasQ"`
		AfterTyping float64 `json:"afterTyping"`
	} `json:"valueAsks"`
}

// sentTokens reads the tokens of a filter argument as sorted "field op value"
// lines. The panel shows a token's label and sends its value: a label in the
// call, or values joined into one token, is a failure of its own.
func sentTokens(t *testing.T, raw any) []string {
	t.Helper()
	list, ok := raw.([]any)
	if !ok {
		t.Errorf("tokens sent as %T %v, not a list", raw, raw)
		return nil
	}
	out := []string{}
	for _, item := range list {
		tok, _ := item.(map[string]any)
		if len(tok) != 3 {
			t.Errorf("token sent as %v: a token is field, op and value, nothing else", item)
		}
		out = append(out, fmt.Sprintf("%v %v %v", tok["field"], tok["op"], tok["value"]))
	}
	slices.Sort(out)
	return out
}

func checkFilterBar(t *testing.T, fb *filterBarShot, wide bool) {
	t.Helper()
	wantLayout := "phone"
	if wide {
		wantLayout = "desktop"
	}
	start := []string{"Assignee = me, Bob Reviewer", "Priority = High", "Completed = No"}
	if fb.Layout != wantLayout || !slices.Equal(fb.Chips, start) || !fb.HasSave ||
		!slices.Equal(fb.Pills, []string{"Mine", "In work", "Team high priority *"}) {
		t.Errorf("bar on opening: layout=%q chips=%q pills=%q save=%v, want two assignees in one chip and the active saved filter marked",
			fb.Layout, fb.Chips, fb.Pills, fb.HasSave)
	}
	if !slices.Equal(fb.Fields, []string{"assignee", "column", "sticker:sticker-prio", "sticker:sticker-sprint", "due", "completed"}) || fb.RecentRows != 2 {
		t.Errorf("field list: fields=%q recent=%d", fb.Fields, fb.RecentRows)
	}
	columns := []string{"col-backlog", "col-todo", "col-progress", "col-done"}
	people := []string{"@none", "@any", "@me", "user-alice", "user-bob", "user-carol"}
	if !slices.Equal(fb.ColumnValues, columns) || !slices.Equal(fb.AssigneeRows, people) {
		t.Errorf("value lists: column=%q assignee=%q, want the field's options and None/Any before the suggestions", fb.ColumnValues, fb.AssigneeRows)
	}
	car := slices.IndexFunc(fb.ValueAsks, func(a struct {
		Field       string  `json:"field"`
		Q           string  `json:"q"`
		HasQ        bool    `json:"hasQ"`
		AfterTyping float64 `json:"afterTyping"`
	}) bool {
		return a.Q == "car"
	})
	if len(fb.ValueAsks) < 2 || fb.ValueAsks[0].Q != "" || !fb.ValueAsks[0].HasQ || car < 0 || fb.ValueAsks[car].AfterTyping < 240 {
		t.Errorf("suggestions asked %+v, want field=assignee with q, the first empty, one \"car\" 250 ms after the typing", fb.ValueAsks)
	}
	for _, ask := range fb.ValueAsks {
		if ask.Field != "assignee" {
			t.Errorf("suggestions asked for %q: only the suggested field asks the plugin", ask.Field)
		}
	}

	opening := []string{"assignee = @me", "assignee = user-bob", "completed = no", "sticker:sticker-prio = state-high"}
	with := func(base []string, more ...string) []string {
		out := append(slices.Clone(base), more...)
		slices.Sort(out)
		return out
	}
	without := func(base []string, gone string) []string {
		return slices.DeleteFunc(slices.Clone(base), func(s string) bool { return strings.HasPrefix(s, gone) })
	}
	type sent struct {
		saved  string
		tokens []string
		text   string
	}
	var want []sent
	var chips map[string][]string
	// The recent set with text, applied before the clear: the clear has to
	// drop the text as well as the tokens.
	recent := sent{tokens: []string{"column != col-done"}, text: "kanban"}
	inWork := []string{"assignee = @me", "column = col-progress", "column = col-todo", "completed = no"}
	if !wide {
		cols := with(opening, "column = col-todo", "column = col-progress")
		three := with(cols, "assignee = user-carol")
		noPriority := without(three, "sticker:")
		// None over the people, Alice over None, Bob under "is not".
		ops := with(without(noPriority, "assignee"), "assignee = user-alice", "assignee != user-bob")
		want = []sent{
			{tokens: cols},
			{tokens: three},
			{tokens: noPriority},
			{tokens: ops},
			recent,
		}
		chips = map[string][]string{
			"column":   {"Assignee = me, Bob Reviewer", "Column = In progress, To do", "Priority = High", "Completed = No"},
			"assignee": {"Assignee = me, Bob Reviewer, Carol Dev", "Column = In progress, To do", "Priority = High", "Completed = No"},
			"removed":  {"Assignee = me, Bob Reviewer, Carol Dev", "Column = In progress, To do", "Completed = No"},
			"ops":      {"Assignee != Bob Reviewer", "Assignee = Alice Example", "Column = In progress, To do", "Completed = No"},
		}
		if !slices.Equal(fb.ColumnOps, []string{"=", "!="}) || fb.ApplyLabel != "Apply · 2" || !fb.SheetClosed || !fb.SheetGone {
			t.Errorf("sheet steps: ops=%q apply=%q closedAfterApply=%v closedAfterRecent=%v", fb.ColumnOps, fb.ApplyLabel, fb.SheetClosed, fb.SheetGone)
		}
		if !slices.Equal(fb.OpChips, chips["ops"]) {
			t.Errorf("after None, Alice and Bob under is not: chips %q, want %q", fb.OpChips, chips["ops"])
		}
	} else {
		done := with(opening, "column != col-done")
		three := with(done, "assignee = user-carol")
		noCompleted := without(three, "completed")
		alice := with(without(noCompleted, "assignee"), "assignee = user-alice")
		want = []sent{
			{tokens: done},
			{tokens: three},
			{tokens: noCompleted},
			{tokens: with(without(noCompleted, "assignee"), "assignee = @none")},
			{tokens: alice},
			{tokens: alice, text: "kanban"},
			{tokens: without(alice, "sticker:"), text: "kanban"},
			recent,
		}
		chips = map[string][]string{
			"column":    {"Assignee = me, Bob Reviewer", "Column != Done", "Priority = High", "Completed = No"},
			"assignee":  {"Assignee = me, Bob Reviewer, Carol Dev", "Column != Done", "Priority = High", "Completed = No"},
			"backspace": {"Assignee = me, Bob Reviewer, Carol Dev", "Column != Done", "Priority = High"},
			"none":      {"Assignee = None", "Column != Done", "Priority = High"},
			"alice":     {"Assignee = Alice Example", "Column != Done", "Priority = High"},
			"text":      {"Assignee = Alice Example", "Column != Done", "Priority = High", "“kanban”"},
			"removed":   {"Assignee = Alice Example", "Column != Done", "“kanban”"},
		}
		if fb.DraftChip != "Column=" || fb.DraftChipNot != "Column!=" || !fb.EscClosed || !fb.RecentClosed {
			t.Errorf("dropdown: draft chip %q then %q, closed by Escape %v, closed after a recent set %v",
				fb.DraftChip, fb.DraftChipNot, fb.EscClosed, fb.RecentClosed)
		}
		if !slices.Equal(fb.BackspaceChips, chips["backspace"]) || !slices.Equal(fb.TextChips, chips["text"]) {
			t.Errorf("Backspace left %q, text left %q", fb.BackspaceChips, fb.TextChips)
		}
		if !slices.Equal(fb.NoneChips, chips["none"]) || !slices.Equal(fb.AliceChips, chips["alice"]) {
			t.Errorf("None after people left %q, a person after None left %q", fb.NoneChips, fb.AliceChips)
		}
	}
	want = append(want,
		sent{tokens: []string{}},
		sent{saved: "f_2e47495d"},
		sent{tokens: without(inWork, "completed")},
	)
	if !slices.Equal(fb.ColumnChips, chips["column"]) || !slices.Equal(fb.AssigneeChips, chips["assignee"]) || !slices.Equal(fb.RemovedChips, chips["removed"]) {
		t.Errorf("chips after column %q, after assignee %q, after removing priority %q", fb.ColumnChips, fb.AssigneeChips, fb.RemovedChips)
	}
	if !slices.Equal(fb.RecentChips, []string{"Column != Done", "“kanban”"}) {
		t.Errorf("chips after the recent set: %q", fb.RecentChips)
	}

	if len(fb.Posts) != len(want) {
		t.Fatalf("the board was posted %d times with a filter, want %d: %v", len(fb.Posts), len(want), fb.Posts)
	}
	for i, w := range want {
		post := fb.Posts[i]
		filter, _ := post["filter"].(map[string]any)
		if len(post) != 1 || filter == nil {
			t.Errorf("post %d carried %v, want only the filter argument", i, post)
			continue
		}
		if w.saved != "" {
			if len(filter) != 1 || filter["saved"] != w.saved {
				t.Errorf("post %d sent %v, want the saved filter by its id %q", i, filter, w.saved)
			}
			continue
		}
		if _, hasSaved := filter["saved"]; hasSaved || filter["text"] != w.text {
			t.Errorf("post %d sent %v, want tokens and text %q", i, filter, w.text)
		}
		if got := sentTokens(t, filter["tokens"]); !slices.Equal(got, w.tokens) {
			t.Errorf("post %d sent tokens %q, want %q", i, got, w.tokens)
		}
	}

	if !slices.Equal(fb.PillPills, []string{"Mine", "In work *", "Team high priority"}) ||
		!slices.Equal(fb.PillChips, []string{"Assignee = me", "Column = In progress, To do", "Completed = No"}) {
		t.Errorf("after the pill: pills %q, chips %q", fb.PillPills, fb.PillChips)
	}
	if !slices.Equal(fb.ChangedPills, []string{"Mine", "In work", "Team high priority"}) {
		t.Errorf("a changed set still marks a pill: %q", fb.ChangedPills)
	}
	if !fb.NameFocused || !slices.Equal(fb.SavedPills, []string{"Mine", "In work", "Team high priority", "Urgent *"}) {
		t.Errorf("+ Save: name focused %v, pills after saving %q", fb.NameFocused, fb.SavedPills)
	}
	if fb.BuiltinEdit || fb.RenameStart != "Urgent" || fb.DeleteBlocked != 0 ||
		!slices.Equal(fb.DeletedPills, []string{"Mine *", "In work", "Team high priority"}) {
		t.Errorf("saved filter edit: built-in pencil %v, rename from %q, delete without confirm posted %d, pills after delete %q",
			fb.BuiltinEdit, fb.RenameStart, fb.DeleteBlocked, fb.DeletedPills)
	}
	if len(fb.ClearedChips) != 0 {
		t.Errorf("clear left chips %q", fb.ClearedChips)
	}
}

func TestPluginBoardTilesToggleAndLifecyclePhone(t *testing.T) {
	var got pluginPartBShot
	runFixture(t, "plugins_partb.html", &got)
	checkPluginPartBFlow(t, &got, false)
}

func TestPluginBoardTilesToggleAndLifecycleDesktop(t *testing.T) {
	var got pluginPartBShot
	runWideFixture(t, "plugins_partb.html", &got)
	checkPluginPartBFlow(t, &got, true)
}

func TestPluginSettingsKeepsEditsAcrossSlowLoad(t *testing.T) {
	var got struct {
		Error          string `json:"error"`
		StateAfterLoad struct {
			SaveVisible     bool    `json:"saveVisible"`
			ProjectKey      string  `json:"projectKey"`
			BoardId         string  `json:"boardId"`
			IncludeSubtasks string  `json:"includeSubtasks"`
			ExposeToAgents  string  `json:"exposeToAgents"`
			MoveCardAllow   string  `json:"moveCardAllow"`
			CommentTaskOff  string  `json:"commentTaskOff"`
			AssignedPush    string  `json:"assignedPush"`
			MentionedPush   string  `json:"mentionedPush"`
			SecretTyped     *string `json:"secretTyped"`
		} `json:"stateAfterLoad"`
		PatchCount int            `json:"patchCount"`
		PatchBody  map[string]any `json:"patchBody"`
	}
	runFixture(t, "plugins_settings_race.html", &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	s := got.StateAfterLoad
	if !s.SaveVisible {
		t.Error("save bar disappeared after delayed GET resolved")
	}
	if s.ProjectKey != "NORTH" || s.ExposeToAgents != "false" || s.MoveCardAllow != "true" || s.MentionedPush != "true" {
		t.Errorf("user edits before delayed GET were lost: %+v", s)
	}
	if s.SecretTyped == nil || *s.SecretTyped != "typed-before-load" {
		t.Errorf("the secret editor the person was typing into closed when the instance came in: %v", s.SecretTyped)
	}
	if s.BoardId != "77" || s.IncludeSubtasks != "true" || s.CommentTaskOff != "true" || s.AssignedPush != "false" {
		t.Errorf("untouched fields did not adopt fresh host values: %+v", s)
	}
	if got.PatchCount != 1 || got.PatchBody == nil {
		t.Fatalf("expected 1 PATCH after slow load, got count=%d body=%+v", got.PatchCount, got.PatchBody)
	}
	settings, _ := got.PatchBody["settings"].(map[string]any)
	policy, _ := got.PatchBody["toolPolicy"].(map[string]any)
	push, _ := got.PatchBody["pushPrefs"].(map[string]any)
	if settings == nil || settings["projectKey"] != "NORTH" || settings["boardId"] != float64(77) || settings["includeSubtasks"] != true {
		t.Errorf("PATCH settings mismatch: %+v", settings)
	}
	if got.PatchBody["exposeToAgents"] != false {
		t.Errorf("PATCH exposeToAgents = %v, want false", got.PatchBody["exposeToAgents"])
	}
	if policy == nil || policy["move_card"] != "allow" || policy["comment_task"] != "off" {
		t.Errorf("PATCH toolPolicy mismatch: %+v", policy)
	}
	if push == nil || push["mentioned"] != true || push["assigned"] != false {
		t.Errorf("PATCH pushPrefs mismatch: %+v", push)
	}
}

func TestPluginSandboxIsolationAndBridge(t *testing.T) {
	parallel(t)
	const pageCSP = "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'"
	pageHTML := `<!doctype html><meta charset="utf-8"><body><script>
const send = (id, method, params) => parent.postMessage({ jsonrpc: "2.0", id, method, params }, "*");
let cookieDenied = false, parentCookieDenied = false;
try { document.cookie; } catch (e) { cookieDenied = e.name === "SecurityError"; }
try { parent.document.cookie; } catch (e) { parentCookieDenied = e.name === "SecurityError"; }
parent.postMessage({
  kind: "sandbox-probe",
  phase: "isolation",
  origin: window.origin,
  cookieDenied,
  parentCookieDenied,
}, "*");
addEventListener("securitypolicyviolation", (ev) => {
  parent.postMessage({ kind: "sandbox-probe", phase: "csp", directive: ev.effectiveDirective }, "*");
});
fetch("/api/host").then(() => {
  parent.postMessage({ kind: "sandbox-probe", phase: "fetch", denied: false }, "*");
}).catch(() => {
  parent.postMessage({ kind: "sandbox-probe", phase: "fetch", denied: true }, "*");
});
addEventListener("message", (ev) => {
  const msg = ev.data;
  if (!msg || msg.jsonrpc !== "2.0" || msg.id === undefined) return;
  parent.postMessage({ kind: "sandbox-rpc", id: msg.id, result: msg.result || null, error: msg.error || null }, "*");
});
send(1, "ui/initialize", {});
send(2, "tools/call", { name: "jira__move_card", arguments: { cardId: "ACME-1", columnId: "done" } });
send(3, "tools/call", { name: "secret_dump", arguments: {} });
send(4, "tools/call", { name: "view_summary", arguments: {} });
send(5, "tools/call", { name: "rerun_job", arguments: { jobId: "test-auth" } });
</script></body>`

	for _, sc := range []struct{ name, size, pointer string }{
		{"phone", phoneScreen, phonePointer},
		{"desktop", deskScreen, deskPointer},
	} {
		t.Run(sc.name, func(t *testing.T) {
			var hostHits atomic.Int32
			var mu sync.Mutex
			var actions []pluginActionPost
			serve := map[string]http.Handler{
				"/api/host": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hostHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"hostName":"helios"}`))
				}),
				"/api/plugins/instances/inst-insights-4/pages/insights": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.Header().Set("Content-Security-Policy", pageCSP)
					w.Header().Set("X-Content-Type-Options", "nosniff")
					w.Header().Set("Referrer-Policy", "no-referrer")
					w.Header().Set("Cache-Control", "no-store")
					_, _ = w.Write([]byte(pageHTML))
				}),
				"/api/plugins/instances/inst-insights-4/views/summary": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"viewId":"summary","kind":"tiles","data":{"title":"Build summary","tiles":[{"id":"pass","label":"Pass rate","value":"94%","tone":"ok"}]},"actionSchemas":{},"status":{"state":"ok","missingSecrets":[]},"fetchedAt":"2026-12-19T11:00:00Z"}`))
				}),
				"/api/actions": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					var post pluginActionPost
					_ = json.Unmarshal(body, &post)
					mu.Lock()
					actions = append(actions, post)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true,"result":{"content":[{"type":"text","text":"rerun queued"}]},"status":{"state":"ok","missingSecrets":[]}}`))
				}),
			}
			var got struct {
				Error           string `json:"error"`
				SandboxAttr     string `json:"sandboxAttr"`
				ReferrerAttr    string `json:"referrerAttr"`
				ParentHasCookie bool   `json:"parentHasCookie"`
				Probe           struct {
					Origin             string `json:"origin"`
					CookieDenied       bool   `json:"cookieDenied"`
					ParentCookieDenied bool   `json:"parentCookieDenied"`
				} `json:"probe"`
				FetchProbe struct {
					Denied bool `json:"denied"`
				} `json:"fetchProbe"`
				CspProbe *struct {
					Directive string `json:"directive"`
				} `json:"cspProbe"`
				InitReply struct {
					Result map[string]any `json:"result"`
				} `json:"initReply"`
				ForeignReply struct {
					Error struct {
						Code int `json:"code"`
					} `json:"error"`
				} `json:"foreignReply"`
				UndeclaredReply struct {
					Error struct {
						Code int `json:"code"`
					} `json:"error"`
				} `json:"undeclaredReply"`
				ViewReply struct {
					Result struct {
						StructuredContent struct {
							Title string `json:"title"`
						} `json:"structuredContent"`
					} `json:"result"`
				} `json:"viewReply"`
				ActionReply struct {
					Result struct {
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"result"`
				} `json:"actionReply"`
			}
			runFixtureServing(t, "plugins_sandbox.html", sc.size, sc.pointer, serve, &got)
			if got.Error != "" {
				t.Fatal(got.Error)
			}
			if got.SandboxAttr != "allow-scripts allow-forms" || strings.Contains(got.SandboxAttr, "allow-same-origin") {
				t.Errorf("unsafe sandbox attribute: %q", got.SandboxAttr)
			}
			if got.ReferrerAttr != "no-referrer" {
				t.Errorf("expected referrerpolicy=no-referrer, got %q", got.ReferrerAttr)
			}
			if !got.ParentHasCookie || got.Probe.Origin != "null" || !got.Probe.CookieDenied || !got.Probe.ParentCookieDenied {
				t.Errorf("iframe isolation broken: parentCookie=%v probe=%+v", got.ParentHasCookie, got.Probe)
			}
			if !got.FetchProbe.Denied || hostHits.Load() != 0 {
				t.Errorf("iframe fetch reached panel API: denied=%v hostHits=%d", got.FetchProbe.Denied, hostHits.Load())
			}
			if got.CspProbe == nil || got.CspProbe.Directive != "connect-src" {
				t.Errorf("expected connect-src CSP violation, got %+v", got.CspProbe)
			}
			if got.InitReply.Result["protocolVersion"] != "2025-11-21" {
				t.Errorf("ui/initialize reply mismatch: %+v", got.InitReply)
			}
			if got.ForeignReply.Error.Code != -32602 || got.UndeclaredReply.Error.Code != -32602 {
				t.Errorf("bridge did not reject foreign/undeclared tools: foreign=%+v undeclared=%+v", got.ForeignReply, got.UndeclaredReply)
			}
			if got.ViewReply.Result.StructuredContent.Title != "Build summary" {
				t.Errorf("declared view tool reply mismatch: %+v", got.ViewReply)
			}
			if len(got.ActionReply.Result.Content) == 0 || got.ActionReply.Result.Content[0].Text != "rerun queued" {
				t.Errorf("declared action tool reply mismatch: %+v", got.ActionReply)
			}
			mu.Lock()
			gotActions := slices.Clone(actions)
			mu.Unlock()
			if len(gotActions) != 1 || gotActions[0].Kind != "plugin.action" || gotActions[0].Target != "inst-insights-4" ||
				gotActions[0].Params.Tool != "rerun_job" || gotActions[0].Params.Args["jobId"] != "test-auth" {
				t.Errorf("sandbox action posts = %+v, want exactly 1 rerun_job post", gotActions)
			}
		})
	}
}
