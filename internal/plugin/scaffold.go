package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ScaffoldOptions configures generation of a starter Go plugin.
type ScaffoldOptions struct {
	Name  string
	Dir   string
	Build bool
}

// Scaffold creates a minimal Go plugin directory with a manifest, SVG icons,
// a stdlib-only stdio MCP server (implementing chip, list view, and one action),
// and a short README. When Build is true, it compiles bin/server immediately.
func Scaffold(opts ScaffoldOptions) error {
	if !idPattern.MatchString(opts.Name) {
		return fmt.Errorf("plugin name %q must match %s", opts.Name, idPattern.String())
	}
	dir := opts.Dir
	if dir == "" {
		dir = opts.Name
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(absDir); err == nil {
		if len(entries) > 0 {
			return fmt.Errorf("directory %q already exists and is not empty", dir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := os.MkdirAll(filepath.Join(absDir, "icons"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(absDir, "bin"), 0o755); err != nil {
		return err
	}

	title := titleFromID(opts.Name)
	manifest := Manifest{
		APIVersion:  CurrentAPIVersion,
		ID:          opts.Name,
		Name:        title,
		Version:     "0.1.0",
		Description: fmt.Sprintf("Starter %s plugin for aacpanel", title),
		Icon:        "icon.svg",
		Icons:       map[string]string{"items": "icons/items.svg"},
		Chip:        &ChipSpec{Tool: "view_chip", Refresh: &RefreshSpec{EveryMin: 5}},
		Server:      ServerSpec{Command: []string{"bin/server"}},
		Views: []ViewSpec{
			{
				ID:      "items",
				Title:   "Items",
				Kind:    KindList,
				Tool:    "view_items",
				Tab:     true,
				Refresh: &RefreshSpec{OnOpen: true, EveryMin: 5},
			},
		},
		Actions: []ActionSpec{
			{
				Tool:    "ack_item",
				Title:   "Acknowledge item",
				Changes: true,
			},
		},
	}
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	manifestRaw = append(manifestRaw, '\n')

	files := map[string]string{
		ManifestFile:      string(manifestRaw),
		"icon.svg":        scaffoldIconSVG,
		"icons/items.svg": scaffoldItemsIconSVG,
		"go.mod":          fmt.Sprintf("module %s-plugin\n\ngo 1.24\n", opts.Name),
		"main.go":         scaffoldServerSource(opts.Name, title),
		"README.md":       scaffoldReadme(opts.Name, title),
	}
	for rel, content := range files {
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}

	if opts.Build {
		// A plugin needs no stamp of its repository, and asking for one fails
		// under a .git that git does not read, such as the empty one the
		// sandbox of codex leaves above a temporary directory.
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", "bin/server", ".")
		cmd.Dir = absDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("build plugin server: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func titleFromID(id string) string {
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '-' || r == '_' })
	for i, p := range parts {
		if len(p) == 0 {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

const scaffoldIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5">
  <rect x="2" y="2" width="12" height="12" rx="3"/>
  <path d="M5 8h6M8 5v6"/>
</svg>
`

const scaffoldItemsIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5">
  <path d="M3 4h10M3 8h10M3 12h7"/>
</svg>
`

func scaffoldReadme(id, title string) string {
	return fmt.Sprintf(`# %s

Starter MCP plugin (%s) for aacpanel.

## Build and check

`+"```sh"+`
go build -o bin/server .
aacpanel-exec plugin check .
`+"```"+`
`, title, id)
}

func scaffoldServerSource(id, title string) string {
	return fmt.Sprintf(`package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

const (
	pluginID        = %q
	pluginTitle     = %q
	protocolVersion = "2025-11-25"
)

type request struct {
	JSONRPC string          `+"`json:\"jsonrpc\"`"+`
	ID      json.RawMessage `+"`json:\"id,omitempty\"`"+`
	Method  string          `+"`json:\"method\"`"+`
	Params  json.RawMessage `+"`json:\"params,omitempty\"`"+`
}

type response struct {
	JSONRPC string          `+"`json:\"jsonrpc\"`"+`
	ID      json.RawMessage `+"`json:\"id\"`"+`
	Result  any             `+"`json:\"result,omitempty\"`"+`
	Error   *rpcErr         `+"`json:\"error,omitempty\"`"+`
}

type rpcErr struct {
	Code    int    `+"`json:\"code\"`"+`
	Message string `+"`json:\"message\"`"+`
}

func main() {
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 64<<10), 8<<20)
	enc := json.NewEncoder(os.Stdout)
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcErr{Code: -32700, Message: "invalid JSON"}})
			continue
		}
		if len(req.ID) == 0 || bytes.Equal(bytes.TrimSpace(req.ID), []byte("null")) {
			continue
		}
		if resp := handle(req); resp != nil {
			if err := enc.Encode(resp); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
	if err := scan.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func handle(req request) *response {
	switch req.Method {
	case "initialize":
		return &response{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": pluginID, "title": pluginTitle, "version": "0.1.0"},
			},
		}
	case "ping":
		return &response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": tools()}}
	case "tools/call":
		return callTool(req.ID, req.Params)
	default:
		return &response{JSONRPC: "2.0", ID: req.ID, Error: &rpcErr{Code: -32601, Message: "unknown method " + req.Method}}
	}
}

func tools() []map[string]any {
	return []map[string]any{
		{
			"name":        "view_chip",
			"title":       "Contour chip",
			"description": "Returns the compact contour chip segments.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "view_items",
			"title":       "Items",
			"description": "Lists sample items.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "ack_item",
			"title":       "Acknowledge item",
			"description": "Marks one item acknowledged.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "Item identifier"},
				},
			},
			"annotations": map[string]any{"readOnlyHint": false},
		},
	}
}

func callTool(id, params json.RawMessage) *response {
	var call struct {
		Name      string         `+"`json:\"name\"`"+`
		Arguments map[string]any `+"`json:\"arguments\"`"+`
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return &response{JSONRPC: "2.0", ID: id, Error: &rpcErr{Code: -32602, Message: "invalid params"}}
	}
	switch call.Name {
	case "view_chip":
		data := map[string]any{
			"tone": "ok",
			"segments": []map[string]any{
				{"icon": "items", "value": "1", "tone": "ok", "view": "items"},
			},
		}
		return okStructured(id, "1 item", data)
	case "view_items":
		data := map[string]any{
			"title": pluginTitle,
			"items": []map[string]any{
				{
					"id":       "item-1",
					"title":    "Sample item",
					"subtitle": "Starter row from " + pluginID,
					"badges":   []map[string]any{{"label": "ready", "tone": "ok"}},
					"actions":  []map[string]any{{"tool": "ack_item", "title": "Acknowledge", "args": map[string]any{"id": "item-1"}}},
				},
			},
		}
		return okStructured(id, "1 item", data)
	case "ack_item":
		itemID, _ := call.Arguments["id"].(string)
		if itemID == "" {
			return &response{
				JSONRPC: "2.0",
				ID:      id,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": "missing required argument id"}},
				},
			}
		}
		return &response{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "acknowledged " + itemID}},
			},
		}
	default:
		return &response{JSONRPC: "2.0", ID: id, Error: &rpcErr{Code: -32602, Message: "unknown tool " + call.Name}}
	}
}

func okStructured(id json.RawMessage, summary string, data map[string]any) *response {
	return &response{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content":           []map[string]any{{"type": "text", "text": summary}},
			"structuredContent": data,
		},
	}
}
`, id, title)
}
