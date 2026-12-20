package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
