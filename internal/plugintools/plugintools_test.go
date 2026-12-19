package plugintools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestJoinAndSplitToolName(t *testing.T) {
	name := JoinToolName("github_acme", "rerun_ci")
	if name != "github_acme__rerun_ci" {
		t.Fatalf("JoinToolName = %q", name)
	}
	inst, tool, ok := SplitToolName(name)
	if !ok || inst != "github_acme" || tool != "rerun_ci" {
		t.Fatalf("SplitToolName(%q) = (%q, %q, %v)", name, inst, tool, ok)
	}
	if !IsPluginTool(name) {
		t.Fatalf("IsPluginTool(%q) = false", name)
	}
	for _, bad := range []string{"", "checklist", "send_to_session", "__tool", "inst__"} {
		if _, _, ok := SplitToolName(bad); ok || IsPluginTool(bad) {
			t.Errorf("SplitToolName(%q) succeeded unexpectedly", bad)
		}
	}
}

func TestLookupAndCallRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugins/agent/tools":
			var req LookupRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(LookupResponse{
				ContourID: 2,
				Contour:   "acme",
				Tools: []Tool{{
					Name:       JoinToolName("gh_acme", "view_prs"),
					InstanceID: "gh_acme",
					PluginID:   "gh",
					Tool:       "view_prs",
					Policy:     PolicyAllow,
					ReadOnly:   true,
				}},
			})
		case "/api/plugins/agent/call":
			var req CallRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(CallResponse{Text: "called " + req.Name})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	got, err := Lookup(context.Background(), srv.URL, LookupRequest{Agent: "claude", CWD: "/srv/proj"})
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got.Contour != "acme" || len(got.Tools) != 1 || got.Tools[0].Name != "gh_acme__view_prs" {
		t.Fatalf("unexpected lookup response: %+v", got)
	}
	res, err := Call(context.Background(), srv.URL, CallRequest{Name: "gh_acme__view_prs"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.Text != "called gh_acme__view_prs" || res.IsError {
		t.Fatalf("unexpected call response: %+v", res)
	}
}
