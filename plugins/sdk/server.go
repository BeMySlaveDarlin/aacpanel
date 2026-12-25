// Package sdk provides the shared stdio MCP server loop and runtime file
// contract helpers used by panel plugins written in Go.
package sdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
)

// Protocols lists MCP protocol revisions understood by the SDK, newest first.
var Protocols = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const maxMessageBytes = 8 << 20

const (
	codeParse         = -32700
	codeInvalidReq    = -32600
	codeNoMethod      = -32601
	codeInvalidParams = -32602
)

// CallResult is the output returned by a Tool handler.
type CallResult struct {
	Summary    string
	Structured any
	IsError    bool
}

// TextResult returns a plain-text success result.
func TextResult(summary string) *CallResult {
	return &CallResult{Summary: summary}
}

// StructuredResult returns a success result carrying both a text summary and
// structuredContent matching the view or event schema.
func StructuredResult(summary string, data any) *CallResult {
	return &CallResult{Summary: summary, Structured: data}
}

// NeedsResult returns a success result asking the host UI to collect required
// fields described by inputSchema and retry the action with args.fields.
func NeedsResult(summary, title, description string, inputSchema map[string]any) *CallResult {
	needs := map[string]any{
		"title":       title,
		"inputSchema": inputSchema,
	}
	if description != "" {
		needs["description"] = description
	}
	return StructuredResult(summary, map[string]any{"needs": needs})
}

// ErrorResult returns a tool-level error result without failing the RPC frame.
func ErrorResult(msg string) *CallResult {
	return &CallResult{Summary: msg, IsError: true}
}

// Tool describes one MCP tool exposed by a plugin server.
type Tool struct {
	Name            string
	Title           string
	Description     string
	InputSchema     map[string]any
	InputSchemaFunc func(ctx context.Context) map[string]any
	ReadOnly        bool
	Destructive     *bool
	Call            func(ctx context.Context, args json.RawMessage) (*CallResult, error)
}

// Resource describes one MCP resource (such as a ui:// HTML page).
type Resource struct {
	URI      string
	Name     string
	Title    string
	MIMEType string
	Text     string
	Read     func(ctx context.Context) (string, error)
}

// Server serves MCP JSON-RPC 2.0 over newline-delimited stdio.
type Server struct {
	Name      string
	Title     string
	Version   string
	Tools     []Tool
	Resources []Resource
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio handles requests on os.Stdin and writes replies to os.Stdout until
// EOF or termination signal.
func (s *Server) ServeStdio(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return s.Serve(sigCtx, os.Stdin, os.Stdout)
}

// Serve reads newline-delimited JSON-RPC 2.0 messages from in and writes
// responses to out until EOF or context cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 64<<10), maxMessageBytes)
	enc := json.NewEncoder(out)
	for scan.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := s.handleLine(ctx, line)
		if resp == nil {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scan.Err()
}

func (s *Server) handleLine(ctx context.Context, line []byte) *rpcResponse {
	if !json.Valid(line) {
		return errResponse(nil, codeParse, "invalid JSON")
	}
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errResponse(nil, codeInvalidReq, "message must be a JSON object")
	}
	trimmedID := bytes.TrimSpace(req.ID)
	if len(trimmedID) == 0 || bytes.Equal(trimmedID, []byte("null")) || req.Method == "" {
		return nil
	}
	switch req.Method {
	case "initialize":
		return okResponse(req.ID, s.initialize(req.Params))
	case "ping":
		return okResponse(req.ID, map[string]any{})
	case "tools/list":
		refreshLoadedContext()
		return okResponse(req.ID, map[string]any{"tools": s.listTools(ctx)})
	case "tools/call":
		refreshLoadedContext()
		return s.callTool(ctx, req.ID, req.Params)
	case "resources/list":
		return okResponse(req.ID, map[string]any{"resources": s.listResources()})
	case "resources/read":
		refreshLoadedContext()
		return s.readResource(ctx, req.ID, req.Params)
	default:
		return errResponse(req.ID, codeNoMethod, "unknown method "+req.Method)
	}
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var asked struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &asked)
	ver := Protocols[0]
	if slices.Contains(Protocols, asked.ProtocolVersion) {
		ver = asked.ProtocolVersion
	}
	caps := map[string]any{
		"tools": map[string]any{},
	}
	if len(s.Resources) > 0 {
		caps["resources"] = map[string]any{}
	}
	info := map[string]any{
		"name":    s.Name,
		"version": s.Version,
	}
	if s.Title != "" {
		info["title"] = s.Title
	}
	return map[string]any{
		"protocolVersion": ver,
		"capabilities":    caps,
		"serverInfo":      info,
	}
}

func (s *Server) listTools(ctx context.Context) []map[string]any {
	out := make([]map[string]any, 0, len(s.Tools))
	for _, t := range s.Tools {
		schema := t.InputSchema
		if t.InputSchemaFunc != nil {
			if dyn := t.InputSchemaFunc(ctx); dyn != nil {
				schema = dyn
			}
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		ann := map[string]any{"readOnlyHint": t.ReadOnly}
		if t.Destructive != nil {
			ann["destructiveHint"] = *t.Destructive
		}
		entry := map[string]any{
			"name":        t.Name,
			"inputSchema": schema,
			"annotations": ann,
		}
		if t.Title != "" {
			entry["title"] = t.Title
		}
		if t.Description != "" {
			entry["description"] = t.Description
		}
		out = append(out, entry)
	}
	return out
}

func (s *Server) callTool(ctx context.Context, id json.RawMessage, params json.RawMessage) *rpcResponse {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return errResponse(id, codeInvalidParams, "invalid tool call params: "+err.Error())
	}
	idx := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == call.Name })
	if idx < 0 {
		return errResponse(id, codeInvalidParams, fmt.Sprintf("unknown tool %q", call.Name))
	}
	args := call.Arguments
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := s.Tools[idx].Call(ctx, args)
	if err != nil {
		return okResponse(id, map[string]any{
			"isError": true,
			"content": []map[string]any{{"type": "text", "text": err.Error()}},
		})
	}
	if res == nil {
		res = TextResult("ok")
	}
	body := map[string]any{
		"content": []map[string]any{{"type": "text", "text": res.Summary}},
	}
	if res.Structured != nil {
		body["structuredContent"] = res.Structured
	}
	if res.IsError {
		body["isError"] = true
	}
	return okResponse(id, body)
}

func (s *Server) listResources() []map[string]any {
	out := make([]map[string]any, 0, len(s.Resources))
	for _, r := range s.Resources {
		entry := map[string]any{"uri": r.URI}
		if r.Name != "" {
			entry["name"] = r.Name
		}
		if r.Title != "" {
			entry["title"] = r.Title
		}
		if r.MIMEType != "" {
			entry["mimeType"] = r.MIMEType
		}
		out = append(out, entry)
	}
	return out
}

func (s *Server) readResource(ctx context.Context, id json.RawMessage, params json.RawMessage) *rpcResponse {
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return errResponse(id, codeInvalidParams, "invalid resource params: "+err.Error())
	}
	idx := slices.IndexFunc(s.Resources, func(r Resource) bool { return r.URI == req.URI })
	if idx < 0 {
		return errResponse(id, codeInvalidParams, fmt.Sprintf("unknown resource %q", req.URI))
	}
	r := s.Resources[idx]
	text := r.Text
	if r.Read != nil {
		var err error
		text, err = r.Read(ctx)
		if err != nil {
			return errResponse(id, -32000, fmt.Sprintf("read resource %q: %v", req.URI, err))
		}
	}
	item := map[string]any{"uri": r.URI, "text": text}
	if r.MIMEType != "" {
		item["mimeType"] = r.MIMEType
	}
	return okResponse(id, map[string]any{"contents": []map[string]any{item}})
}

func okResponse(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func errResponse(id json.RawMessage, code int, msg string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}
