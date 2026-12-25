package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestServerProtocolRoundTrip(t *testing.T) {
	srv := &Server{
		Name:    "demo",
		Title:   "Demo",
		Version: "0.1.0",
		Tools: []Tool{
			{
				Name:        "ok_tool",
				Title:       "OK",
				Description: "Returns structured output",
				ReadOnly:    true,
				Call: func(ctx context.Context, args json.RawMessage) (*CallResult, error) {
					return StructuredResult("done", map[string]any{"count": 2}), nil
				},
			},
			{
				Name: "fail_tool",
				Call: func(ctx context.Context, args json.RawMessage) (*CallResult, error) {
					return nil, errors.New("boom")
				},
			},
		},
		Resources: []Resource{
			{
				URI:      "ui://demo/page",
				Name:     "page",
				MIMEType: "text/html",
				Text:     "<h1>hi</h1>",
			},
		},
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ok_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail_tool"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"missing"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"ui://demo/page"}}`,
		"",
	}, "\n")

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("got %d responses (notification should produce none), want 7:\n%s", len(lines), out.String())
	}

	decode := func(idx int) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(lines[idx]), &m); err != nil {
			t.Fatalf("decode line %d: %v", idx, err)
		}
		return m
	}

	initRes := decode(0)["result"].(map[string]any)
	if initRes["protocolVersion"] != "2025-11-25" {
		t.Errorf("unexpected protocolVersion: %v", initRes["protocolVersion"])
	}
	caps := initRes["capabilities"].(map[string]any)
	if _, ok := caps["resources"]; !ok {
		t.Error("expected resources capability")
	}

	toolsRes := decode(1)["result"].(map[string]any)["tools"].([]any)
	if len(toolsRes) != 2 {
		t.Fatalf("got %d tools, want 2", len(toolsRes))
	}

	okRes := decode(2)["result"].(map[string]any)
	if okRes["structuredContent"].(map[string]any)["count"] != float64(2) {
		t.Errorf("unexpected structuredContent: %v", okRes["structuredContent"])
	}

	failRes := decode(3)["result"].(map[string]any)
	if failRes["isError"] != true {
		t.Errorf("expected isError=true for failing tool, got %v", failRes)
	}

	if decode(4)["error"] == nil {
		t.Error("expected RPC error for unknown tool")
	}

	resList := decode(5)["result"].(map[string]any)["resources"].([]any)
	if len(resList) != 1 {
		t.Fatalf("got %d resources, want 1", len(resList))
	}

	resRead := decode(6)["result"].(map[string]any)["contents"].([]any)
	if resRead[0].(map[string]any)["text"] != "<h1>hi</h1>" {
		t.Errorf("unexpected resource body: %v", resRead)
	}
}

func TestServerInputSchemaFunc(t *testing.T) {
	staticSchema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"mode": map[string]any{"type": "string"}},
	}
	override := true
	srv := &Server{
		Name:    "dyn",
		Version: "0.1.0",
		Tools: []Tool{
			{
				Name:        "pick",
				InputSchema: staticSchema,
				InputSchemaFunc: func(ctx context.Context) map[string]any {
					if !override {
						return nil
					}
					return map[string]any{
						"type": "object",
						"properties": map[string]any{
							"mode": map[string]any{"type": "string", "enum": []string{"alpha", "beta"}},
						},
					}
				},
				Call: func(ctx context.Context, args json.RawMessage) (*CallResult, error) {
					return TextResult("ok"), nil
				},
			},
		},
	}

	callList := func() map[string]any {
		t.Helper()
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
		if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
			t.Fatalf("Serve: %v", err)
		}
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		tools := resp["result"].(map[string]any)["tools"].([]any)
		return tools[0].(map[string]any)["inputSchema"].(map[string]any)
	}

	got := callList()
	mode := got["properties"].(map[string]any)["mode"].(map[string]any)
	enumVals, ok := mode["enum"].([]any)
	if !ok || len(enumVals) != 2 || enumVals[0] != "alpha" || enumVals[1] != "beta" {
		t.Fatalf("expected dynamic enum [alpha beta], got %v", mode)
	}

	override = false
	gotFallback := callList()
	modeFallback := gotFallback["properties"].(map[string]any)["mode"].(map[string]any)
	if _, hasEnum := modeFallback["enum"]; hasEnum {
		t.Fatalf("expected fallback to static schema without enum, got %v", modeFallback)
	}
}

func writeTestContext(t *testing.T, path string, repos []string, branch string) {
	t.Helper()
	projects := make([]ProjectContext, 0, len(repos))
	for i, r := range repos {
		projects = append(projects, ProjectContext{
			ID:      i + 1,
			Name:    r,
			Path:    "/srv/" + r,
			Remotes: map[string]string{"origin": "git@github.com:" + r + ".git"},
		})
	}
	payload := struct {
		ContourID   int              `json:"contourId"`
		ContourName string           `json:"contourName"`
		Projects    []ProjectContext `json:"projects"`
		Sessions    []SessionContext `json:"sessions"`
		Settings    map[string]any   `json:"settings"`
	}{
		ContourID:   1,
		ContourName: "acme",
		Projects:    projects,
		Sessions:    []SessionContext{{Name: "s1", CWD: "/srv/acme/alpha", Branch: branch}},
		Settings:    map[string]any{},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func callTestTool(t *testing.T, srv *Server, name string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}` + "\n"
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	res := resp["result"].(map[string]any)
	if res["isError"] == true {
		t.Fatalf("tool %s failed: %v", name, res["content"])
	}
	return res["structuredContent"].(map[string]any)
}

func TestServerReloadsContextBeforeRequestAndClearsCacheOnProjectChange(t *testing.T) {
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	writeTestContext(t, ctxFile, []string{"acme/alpha"}, "main")
	t.Setenv(EnvContextFile, ctxFile)

	contourCtx, err := LoadContext()
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	cache := NewCache(DefaultCacheTTL)
	values := NewFilterValueCache()

	srv := &Server{
		Name:    "ctx",
		Version: "0.1.0",
		Tools: []Tool{
			{
				Name: "inspect",
				InputSchemaFunc: func(context.Context) map[string]any {
					return map[string]any{
						"type": "object",
						"properties": map[string]any{
							"repos": map[string]any{"type": "string", "enum": DiscoverHostRepos(contourCtx, "github.com")},
						},
					}
				},
				Call: func(ctx context.Context, _ json.RawMessage) (*CallResult, error) {
					_, cacheHit := cache.Get("derived")
					if !cacheHit {
						cache.Set("derived", "val", "alpha")
					}
					valHit := true
					if _, err := values.Options(ctx, "repos", func(context.Context) ([]Option, error) {
						valHit = false
						return []Option{{Value: "opt"}}, nil
					}); err != nil {
						return nil, err
					}
					return StructuredResult("ok", map[string]any{
						"repos":    DiscoverHostRepos(contourCtx, "github.com"),
						"branch":   MatchSessionBranchForKey(contourCtx, "LMS-42"),
						"cacheHit": cacheHit,
						"valHit":   valHit,
					}), nil
				},
			},
		},
	}

	got1 := callTestTool(t, srv, "inspect")
	if got1["cacheHit"] != false || got1["valHit"] != false {
		t.Fatalf("first call expected cache miss, got %v", got1)
	}

	// Unchanged file keeps both caches warm.
	got2 := callTestTool(t, srv, "inspect")
	if got2["cacheHit"] != true || got2["valHit"] != true {
		t.Fatalf("unchanged context expected cache hit, got %v", got2)
	}

	// Branch-only change updates live session branches without clearing caches.
	writeTestContext(t, ctxFile, []string{"acme/alpha"}, "feat/LMS-42-fix")
	got3 := callTestTool(t, srv, "inspect")
	if got3["branch"] != "feat/LMS-42-fix" {
		t.Fatalf("branch-only update not visible: got %q", got3["branch"])
	}
	if got3["cacheHit"] != true || got3["valHit"] != true {
		t.Fatalf("branch-only update cleared caches unexpectedly: %v", got3)
	}

	// Adding a project updates the snapshot and invalidates derived caches.
	writeTestContext(t, ctxFile, []string{"acme/alpha", "acme/beta"}, "feat/LMS-42-fix")
	got4 := callTestTool(t, srv, "inspect")
	repos4 := make([]string, 0, len(got4["repos"].([]any)))
	for _, r := range got4["repos"].([]any) {
		repos4 = append(repos4, r.(string))
	}
	if !slices.Equal(repos4, []string{"acme/alpha", "acme/beta"}) {
		t.Fatalf("updated projects not visible: got %v", repos4)
	}
	if got4["cacheHit"] != false || got4["valHit"] != false {
		t.Fatalf("project change did not invalidate caches: %v", got4)
	}

	// tools/list InputSchemaFunc also sees the refreshed context.
	writeTestContext(t, ctxFile, []string{"acme/alpha", "acme/beta", "acme/gamma"}, "feat/LMS-42-fix")
	var listOut bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`+"\n"), &listOut); err != nil {
		t.Fatalf("Serve tools/list: %v", err)
	}
	var listResp map[string]any
	if err := json.Unmarshal(listOut.Bytes(), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	schema := tools[0].(map[string]any)["inputSchema"].(map[string]any)
	enumAny := schema["properties"].(map[string]any)["repos"].(map[string]any)["enum"].([]any)
	if len(enumAny) != 3 {
		t.Fatalf("tools/list schema saw %v, want 3 repos", enumAny)
	}
}

func TestServerContextSnapshotDoesNotChangeMidRequest(t *testing.T) {
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	writeTestContext(t, ctxFile, []string{"acme/alpha"}, "main")
	t.Setenv(EnvContextFile, ctxFile)

	contourCtx, err := LoadContext()
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	srv := &Server{
		Name:    "ctx",
		Version: "0.1.0",
		Tools: []Tool{
			{
				Name: "mid",
				Call: func(context.Context, json.RawMessage) (*CallResult, error) {
					before := DiscoverHostRepos(contourCtx, "github.com")
					writeTestContext(t, ctxFile, []string{"acme/alpha", "acme/beta"}, "main")
					after := DiscoverHostRepos(contourCtx, "github.com")
					return StructuredResult("ok", map[string]any{"before": before, "after": after}), nil
				},
			},
		},
	}

	got1 := callTestTool(t, srv, "mid")
	if len(got1["before"].([]any)) != 1 || len(got1["after"].([]any)) != 1 {
		t.Fatalf("snapshot changed mid-request: %v", got1)
	}
	got2 := callTestTool(t, srv, "mid")
	if len(got2["before"].([]any)) != 2 || len(got2["after"].([]any)) != 2 {
		t.Fatalf("next request did not pick up updated context: %v", got2)
	}
}
