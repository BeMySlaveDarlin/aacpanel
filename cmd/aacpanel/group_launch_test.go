package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
)

func TestGroupPreviewAndUnifiedSavePG(t *testing.T) {
	srv, root := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)

	contour := idOf(t, profilePost(t, mux, "/api/profiles",
		`{"name":"work","configDir":"`+root+`","launch":{"effort":"high"}}`), "profile")
	groupA := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Backend"}`), "group")
	groupB := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Frontend"}`), "group")
	project := idOf(t, profilePost(t, mux, "/api/groups/"+strconv.Itoa(groupA)+"/projects",
		`{"name":"api","path":"`+root+`/api"}`), "project")
	claudeAcc := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts",
		`{"agent":"claude","name":"work-1"}`), "account")

	// Group preview computes effective values over contour and reports problems without writing.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/groups/"+strconv.Itoa(groupA)+"/preview",
		strings.NewReader(`{"launchSet":{"model":"sonnet","effort":"invalid"}}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("group preview: %d %s", w.Code, w.Body.String())
	}
	var gp struct {
		Effective []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
			Layer string `json:"layer"`
		} `json:"effective"`
		Problems []struct {
			Key string `json:"key"`
		} `json:"problems"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &gp); err != nil {
		t.Fatal(err)
	}
	if len(gp.Problems) != 1 || gp.Problems[0].Key != "effort" {
		t.Errorf("group preview problems = %+v, want effort", gp.Problems)
	}
	gotModel := ""
	for _, v := range gp.Effective {
		if v.Key == "model" {
			gotModel = fmt.Sprintf("%v/%s", v.Value, v.Layer)
		}
	}
	if gotModel != "sonnet/group" {
		t.Errorf("group preview model = %q, want sonnet/group", gotModel)
	}

	// Save group launch on groupB, then verify project preview picks it up when drafting groupId=groupB.
	profilePatch(t, mux, "/api/groups/"+strconv.Itoa(groupB), `{"launchSet":{"effort":"low","codexPermissionMode":"auto"}}`)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/projects/"+strconv.Itoa(project)+"/preview",
		strings.NewReader(fmt.Sprintf(`{"groupId":%d}`, groupB))))
	if w.Code != http.StatusOK {
		t.Fatalf("project preview with draft group: %d %s", w.Code, w.Body.String())
	}
	var pp struct {
		Effective []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
			Layer string `json:"layer"`
		} `json:"effective"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pp); err != nil {
		t.Fatal(err)
	}
	layers := map[string]string{}
	for _, v := range pp.Effective {
		layers[v.Key] = fmt.Sprintf("%v/%s", v.Value, v.Layer)
	}
	if layers["effort"] != "low/group" || layers["codexPermissionMode"] != "auto/group" {
		t.Errorf("project preview over groupB = effort:%q codexPermissionMode:%q", layers["effort"], layers["codexPermissionMode"])
	}

	// Home kept on host rejects unified PATCH with 409 and does NOT save launchSet.
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[{"name":"claude-work","configDir":"`+root+`"}]}`))
	code, body := profileCode(t, mux, http.MethodPatch, "/api/groups/"+strconv.Itoa(groupA),
		fmt.Sprintf(`{"launchSet":{"effort":"low"},"bindings":{"claude":%d}}`, claudeAcc))
	if code != http.StatusConflict || !strings.Contains(body, "./install.sh contour apply") {
		t.Fatalf("unified PATCH with unmoved home gave %d %s", code, body)
	}
	tree := contourOf(t, profileGet(t, mux, "/api/profiles"))
	gA := tree["groups"].([]any)[0].(map[string]any)
	if launch, _ := json.Marshal(gA["launch"]); string(launch) != `{}` {
		t.Errorf("refused unified PATCH still saved group launch: %s", launch)
	}

	// Once home is moved, unified PATCH saves bindings and launch together, and null unbinds.
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[{"name":"claude-work","configDir":"`+root+`","moved":true}]}`))
	res := profilePatch(t, mux, "/api/projects/"+strconv.Itoa(project),
		fmt.Sprintf(`{"launchSet":{"effort":"max"},"bindings":{"claude":%d}}`, claudeAcc))
	p := res["project"].(map[string]any)
	if p["bindings"].(map[string]any)["claude"] != float64(claudeAcc) {
		t.Errorf("unified PATCH did not bind claude: %v", p["bindings"])
	}
	res = profilePatch(t, mux, "/api/projects/"+strconv.Itoa(project), `{"bindings":{"claude":null}}`)
	p = res["project"].(map[string]any)
	if len(p["bindings"].(map[string]any)) != 0 {
		t.Errorf("unified PATCH null did not unbind claude: %v", p["bindings"])
	}
}
