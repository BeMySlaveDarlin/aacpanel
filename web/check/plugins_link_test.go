package check

import (
	"slices"
	"strings"
	"testing"
)

type pluginPushLinkReq struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
}

type pluginPushLinkShot struct {
	Error  string `json:"error"`
	Detail struct {
		Search     string              `json:"search"`
		HasInstall bool                `json:"hasInstall"`
		Text       string              `json:"text"`
		BackOk     bool                `json:"backOk"`
		Requests   []pluginPushLinkReq `json:"requests"`
	} `json:"detail"`
	Tab struct {
		Search   string              `json:"search"`
		Text     string              `json:"text"`
		Requests []pluginPushLinkReq `json:"requests"`
	} `json:"tab"`
	Legacy struct {
		Search     string              `json:"search"`
		HasInstall bool                `json:"hasInstall"`
		Sub        string              `json:"sub"`
		Text       string              `json:"text"`
		Requests   []pluginPushLinkReq `json:"requests"`
	} `json:"legacy"`
	Review struct {
		Search    string `json:"search"`
		HasPlugin bool   `json:"hasPlugin"`
		Text      string `json:"text"`
	} `json:"review"`
	MissingInstance struct {
		HasInstall bool                `json:"hasInstall"`
		Error      string              `json:"error"`
		Requests   []pluginPushLinkReq `json:"requests"`
	} `json:"missingInstance"`
	MissingView struct {
		HasInstall bool                `json:"hasInstall"`
		Error      string              `json:"error"`
		Requests   []pluginPushLinkReq `json:"requests"`
	} `json:"missingView"`
}

func hasPluginReq(reqs []pluginPushLinkReq, method, path string, check func(map[string]any) bool) bool {
	return slices.ContainsFunc(reqs, func(r pluginPushLinkReq) bool {
		return r.Method == method && r.Path == path && (check == nil || check(r.Body))
	})
}

func checkPluginPushLink(t *testing.T, got *pluginPushLinkShot) {
	t.Helper()
	if got.Error != "" {
		t.Fatalf("fixture failed: %s", got.Error)
	}

	if got.Detail.Search != "" || got.Detail.HasInstall || !got.Detail.BackOk ||
		!strings.Contains(got.Detail.Text, "OAuth PKCE token refresh and rotation family") {
		t.Errorf("instance detail deep link unexpected: %+v", got.Detail)
	}
	if !hasPluginReq(got.Detail.Requests, "POST", "/api/plugins/instances/inst-github-4/views/pr_detail", func(b map[string]any) bool {
		args, _ := b["args"].(map[string]any)
		return args != nil && args["repo"] == "acme/shop" && args["number"] == float64(418)
	}) {
		t.Errorf("detail deep link did not post expected viewArgs: %+v", got.Detail.Requests)
	}

	if got.Tab.Search != "" || !strings.Contains(got.Tab.Text, "Filtered by filter: mine") || !strings.Contains(got.Tab.Text, "My filtered PR item") {
		t.Errorf("instance tab deep link unexpected: %+v", got.Tab)
	}
	if !hasPluginReq(got.Tab.Requests, "POST", "/api/plugins/instances/inst-github-4/views/prs", func(b map[string]any) bool {
		args, _ := b["args"].(map[string]any)
		return args != nil && args["filter"] == "mine"
	}) {
		t.Errorf("tab deep link did not post expected viewArgs: %+v", got.Tab.Requests)
	}

	if got.Legacy.Search != "" || got.Legacy.HasInstall ||
		!strings.Contains(got.Legacy.Text, "Fix queue race on rapid retry backoff") ||
		!strings.Contains(got.Legacy.Sub, "acme/api") {
		t.Errorf("legacy plugin+view deep link unexpected: %+v", got.Legacy)
	}
	if !hasPluginReq(got.Legacy.Requests, "POST", "/api/plugins/instances/inst-github-4/views/pr_detail", func(b map[string]any) bool {
		args, _ := b["args"].(map[string]any)
		return args != nil && args["repo"] == "acme/api" && args["number"] == float64(421)
	}) {
		t.Errorf("legacy deep link did not post expected viewArgs: %+v", got.Legacy.Requests)
	}

	if got.Review.Search != "" || got.Review.HasPlugin || !strings.Contains(got.Review.Text, "Acme contour") {
		t.Errorf("review deep link unexpected: %+v", got.Review)
	}

	if got.MissingInstance.HasInstall || !strings.Contains(got.MissingInstance.Error, "missing-inst") {
		t.Errorf("missing instance link unexpected: %+v", got.MissingInstance)
	}
	if hasPluginReq(got.MissingInstance.Requests, "POST", "/api/plugins/instances/missing-inst/views/pr_detail", nil) ||
		hasPluginReq(got.MissingInstance.Requests, "GET", "/api/plugins/instances/missing-inst/views/pr_detail", nil) {
		t.Errorf("missing instance should not fetch view: %+v", got.MissingInstance.Requests)
	}

	if got.MissingView.HasInstall || !strings.Contains(got.MissingView.Error, "no_such_view") {
		t.Errorf("missing view link unexpected: %+v", got.MissingView)
	}
	if hasPluginReq(got.MissingView.Requests, "POST", "/api/plugins/instances/inst-github-4/views/no_such_view", nil) ||
		hasPluginReq(got.MissingView.Requests, "GET", "/api/plugins/instances/inst-github-4/views/no_such_view", nil) {
		t.Errorf("missing view should not fetch view: %+v", got.MissingView.Requests)
	}
}

func TestPluginPushLinkPhone(t *testing.T) {
	var got pluginPushLinkShot
	runFixture(t, "plugins_push_link.html", &got)
	checkPluginPushLink(t, &got)
}

func TestPluginPushLinkDesktop(t *testing.T) {
	var got pluginPushLinkShot
	runWideFixture(t, "plugins_push_link.html", &got)
	checkPluginPushLink(t, &got)
}
