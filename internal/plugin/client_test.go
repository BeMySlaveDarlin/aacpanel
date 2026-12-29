package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func buildProbePlugin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module probe-plugin\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const src = `package main

import (
	"bufio"
	"encoding/json"
	"os"
	"time"
)

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	if mode == "hang" {
		time.Sleep(10 * time.Second)
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scan.Scan() {
		var req struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
			Params json.RawMessage ` + "`json:\"params\"`" + `
		}
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil || len(req.ID) == 0 {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
				"serverInfo":      map[string]any{"name": "probe", "version": "0.1.0"},
			}
		case "tools/list":
			tools := []map[string]any{
				{
					"name":        "env_view",
					"inputSchema": map[string]any{"type": "object"},
					"annotations": map[string]any{"readOnlyHint": true},
				},
				{
					"name":        "needs_arg",
					"inputSchema": map[string]any{"type": "object", "required": []string{"id"}, "properties": map[string]any{"id": map[string]any{"type": "string"}}},
					"annotations": map[string]any{"readOnlyHint": true},
				},
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			var call struct {
				Name string ` + "`json:\"name\"`" + `
			}
			_ = json.Unmarshal(req.Params, &call)
			if mode == "bad-view" {
				result = map[string]any{
					"content":           []map[string]any{{"type": "text", "text": "bad"}},
					"structuredContent": map[string]any{"items": []map[string]any{{"id": "1"}}},
				}
			} else {
				leak := os.Getenv("AACP_TEST_LEAK")
				home := os.Getenv("HOME")
				cwd, _ := os.Getwd()
				result = map[string]any{
					"content": []map[string]any{{"type": "text", "text": "ok"}},
					"structuredContent": map[string]any{
						"title": "leak=" + leak + ";home=" + home + ";cwd=" + cwd,
						"items": []map[string]any{},
					},
				}
			}
		case "resources/read":
			var p struct {
				URI string ` + "`json:\"uri\"`" + `
			}
			_ = json.Unmarshal(req.Params, &p)
			result = map[string]any{
				"contents": []map[string]any{{"uri": p.URI, "mimeType": "text/html", "text": "<h1>ok</h1>"}},
			}
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", "bin/server", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build probe plugin: %v: %s", err, string(out))
	}
	return dir
}

func TestClientAgainstScaffoldAndMinimalEnv(t *testing.T) {
	scaffoldDir := filepath.Join(t.TempDir(), "sample")
	if err := Scaffold(ScaffoldOptions{Name: "sample", Dir: scaffoldDir, Build: true}); err != nil {
		t.Fatalf("Scaffold: %v", err)
	}
	ctx := context.Background()
	c, err := Start(ctx, ClientOptions{
		Dir:            scaffoldDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer c.Close()

	if _, err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(tools))
	}
	itemsRes, err := c.CallTool(ctx, "view_items", nil)
	if err != nil {
		t.Fatalf("CallTool view_items: %v", err)
	}
	if err := ValidateView(KindList, itemsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView list: %v", err)
	}
	chipRes, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil {
		t.Fatalf("CallTool view_chip: %v", err)
	}
	if err := ValidateView(KindChip, chipRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView chip: %v", err)
	}
	ackRes, err := c.CallTool(ctx, "ack_item", map[string]any{"id": "item-1"})
	if err != nil || ackRes.IsError {
		t.Fatalf("CallTool ack_item: res=%+v err=%v", ackRes, err)
	}
}

func TestClientResourceEnvAndTimeout(t *testing.T) {
	probeDir := buildProbePlugin(t)
	t.Setenv("AACP_TEST_LEAK", "must-not-pass")

	t.Run("resource and minimal env", func(t *testing.T) {
		ctx := context.Background()
		c, err := Start(ctx, ClientOptions{
			Dir:            probeDir,
			Command:        []string{"bin/server"},
			RequestTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer c.Close()

		if _, err := c.Initialize(ctx); err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		viewRes, err := c.CallTool(ctx, "env_view", nil)
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		var payload struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(viewRes.StructuredContent, &payload); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(payload.Title, "leak=;") || !strings.Contains(payload.Title, "home=;") {
			t.Fatalf("child inherited parent env: %q", payload.Title)
		}
		if !strings.Contains(payload.Title, "cwd="+probeDir) {
			t.Fatalf("unexpected child cwd in %q (want %q)", payload.Title, probeDir)
		}
		res, err := c.ReadResource(ctx, "ui://probe/page")
		if err != nil {
			t.Fatalf("ReadResource: %v", err)
		}
		if len(res.Contents) != 1 || res.Contents[0].Text != "<h1>ok</h1>" {
			t.Fatalf("unexpected resource result: %+v", res)
		}
	})

	t.Run("hung server times out and closes promptly", func(t *testing.T) {
		ctx := context.Background()
		c, err := Start(ctx, ClientOptions{
			Dir:            probeDir,
			Command:        []string{"bin/server", "hang"},
			RequestTimeout: 150 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		_, err = c.Initialize(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			_ = c.Close()
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		closeStart := time.Now()
		_ = c.Close()
		if time.Since(closeStart) > 2*time.Second {
			t.Fatalf("Close took %v, expected prompt termination", time.Since(closeStart))
		}
	})
}

func TestClientDrainsStdoutWithoutWaitRace(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module drain-plugin\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const src = `package main

import (
	"bufio"
	"encoding/json"
	"os"
)

func main() {
	scan := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scan.Scan() {
		var req struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
		}
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil || len(req.ID) == 0 {
			continue
		}
		if req.Method == "initialize" {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "drain", "version": "0.1.0"},
			}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
			"content": []map[string]any{{"type": "text", "text": "last-reply"}},
		}})
		os.Exit(0)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-buildvcs=false", "-o", "bin/server", ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build drain plugin: %v: %s", err, out)
	}

	for i := range 10 {
		c, err := Start(context.Background(), ClientOptions{
			Dir:            dir,
			Command:        []string{"bin/server"},
			RequestTimeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("iter %d Start: %v", i, err)
		}
		if _, err := c.Initialize(context.Background()); err != nil {
			_ = c.Close()
			t.Fatalf("iter %d Initialize: %v", i, err)
		}
		res, err := c.CallTool(context.Background(), "bye", nil)
		_ = c.Close()
		if err != nil {
			t.Fatalf("iter %d CallTool: %v", i, err)
		}
		if len(res.Content) != 1 || res.Content[0].Text != "last-reply" {
			t.Fatalf("iter %d unexpected reply: %+v", i, res)
		}
	}
}

func TestTruncateTextPreservesUTF8Runes(t *testing.T) {
	in := "a" + strings.Repeat(string(rune(0x0414)), 250)
	got := truncateText(in, 200)
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("truncateText produced invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("truncateText missing ellipsis: %q", got)
	}
	if n := utf8.RuneCountInString(strings.TrimSuffix(got, "...")); n != 200 {
		t.Fatalf("truncateText kept %d runes, want 200", n)
	}
}
