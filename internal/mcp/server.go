package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// ConfirmField is the required boolean field the panel sends in its
// elicitation/create confirmation form. Codex auto-accepts empty-schema MCP
// forms under approval_policy = never, so requiring this field keeps plugin
// tool confirmations fail-closed.
const ConfirmField = "allow"

// ElicitResult is the client's answer to a server-initiated elicitation/create
// request ("accept", "decline", or "cancel").
type ElicitResult struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// ErrElicitUnsupported reports that the connected MCP client did not advertise
// elicitation capability during initialize.
var ErrElicitUnsupported = errors.New("the MCP client does not support elicitation")

type elicitKey struct{}

type elicitFunc func(ctx context.Context, message string, schema map[string]any) (ElicitResult, error)

// Elicit sends an elicitation/create request to the MCP client connected to
// this tool call's context.
func Elicit(ctx context.Context, message string, schema map[string]any) (ElicitResult, error) {
	fn, ok := ctx.Value(elicitKey{}).(elicitFunc)
	if !ok || fn == nil {
		return ElicitResult{}, ErrElicitUnsupported
	}
	return fn(ctx, message, schema)
}

// Protocols are the versions of MCP the server speaks, newest first. It uses
// nothing a version changed — tools, their list and their call — so it
// answers in the version the client asked for when it knows it.
var Protocols = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Server answers MCP over stdio for one claude process: JSON-RPC 2.0, one
// message a line.
type Server struct {
	// Lead is the server's own first sentence in its word to the session;
	// the line of every tool goes on from it.
	Lead string
	// Tools are the tools the server lists and calls, in the order it lists
	// them.
	Tools []Tool
	// StandingOnly leaves tool guidance to the session's start context, so
	// the handshake carries only the lead and what the place already holds.
	StandingOnly bool
	// More supplies tools scoped to this server's project at its handshake.
	More func() []Tool
	// ExtraInstructions supplies additional instructions appended at initialize
	// (used by Codex to deliver active contour rules without hook truncation).
	ExtraInstructions func() string
	// Bind finds where the claude this server serves works.
	Bind Bind
	// Caller, where the server has it, finds who makes one call from what the
	// call says of itself, its _meta, in place of Bind: one codex process
	// holds many threads and starts a server for each, so the process alone
	// does not tell which thread calls, and codex names the thread in the
	// call.
	Caller func(meta json.RawMessage) Bind

	mu         sync.Mutex
	canElicit  bool
	nextElicit atomic.Int64
	pending    map[string]chan []byte
	eofCh      chan struct{}
	writeMu    sync.Mutex
	enc        *json.Encoder
}

// Allowed are the tools of the server the launcher allows, by the names
// claude gives them.
func (s *Server) Allowed() []string {
	var out []string
	for _, t := range s.available() {
		if t.Allowed {
			out = append(out, Qualified(t.Name))
		}
	}
	return out
}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type reply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// maxLine bounds one message. The arguments of a call are the bulk of one: a
// checklist at its limits is some ten kilobytes, a brief at the collector's
// ceiling four megabytes. A longer line ends the server and takes every tool
// from the session, so the bound stands above the largest call a tool takes.
const maxLine = 8 << 20

// Serve answers messages from in until it ends. ctx is handed to every call
// of a tool. Client responses to server-initiated requests (such as
// elicitation/create) are dispatched directly by the reader while tool calls
// execute in order on a dedicated worker goroutine.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 64<<10), maxLine)
	enc := json.NewEncoder(out)
	eofCh := make(chan struct{})

	s.mu.Lock()
	s.enc = enc
	s.pending = map[string]chan []byte{}
	s.eofCh = eofCh
	s.canElicit = false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.enc = nil
		s.pending = nil
		s.eofCh = nil
		s.mu.Unlock()
	}()

	reqCh := make(chan []byte, 64)
	workerDone := make(chan struct{})
	var writeErr error
	go func() {
		defer close(workerDone)
		elicitCtx := context.WithValue(ctx, elicitKey{}, elicitFunc(s.elicit))
		for line := range reqCh {
			if r := s.answer(elicitCtx, line); r != nil {
				s.writeMu.Lock()
				err := enc.Encode(r)
				if err != nil && writeErr == nil {
					writeErr = err
				}
				s.writeMu.Unlock()
			}
		}
	}()

	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		cp := bytes.Clone(line)
		if s.deliverResponse(cp) {
			continue
		}
		reqCh <- cp
	}
	close(eofCh)
	close(reqCh)
	<-workerDone

	if err := scan.Err(); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writeErr
}

func (s *Server) deliverResponse(line []byte) bool {
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal(line, &head) != nil || head.Method != "" || len(head.ID) == 0 {
		return false
	}
	var compact bytes.Buffer
	if json.Compact(&compact, head.ID) != nil {
		return false
	}
	key := compact.String()
	s.mu.Lock()
	ch, ok := s.pending[key]
	if ok {
		delete(s.pending, key)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	ch <- line
	return true
}

func (s *Server) elicit(ctx context.Context, message string, schema map[string]any) (ElicitResult, error) {
	s.mu.Lock()
	if !s.canElicit || s.enc == nil || s.pending == nil {
		s.mu.Unlock()
		return ElicitResult{}, ErrElicitUnsupported
	}
	id := fmt.Sprintf("aacp-elicit-%d", s.nextElicit.Add(1))
	idRaw, _ := json.Marshal(id)
	key := string(idRaw)
	ch := make(chan []byte, 1)
	s.pending[key] = ch
	enc := s.enc
	eofCh := s.eofCh
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.pending != nil {
			delete(s.pending, key)
		}
		s.mu.Unlock()
	}()

	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "elicitation/create",
		"params": map[string]any{
			"message":         message,
			"requestedSchema": schema,
		},
	}
	s.writeMu.Lock()
	err := enc.Encode(req)
	s.writeMu.Unlock()
	if err != nil {
		return ElicitResult{}, err
	}

	select {
	case raw := <-ch:
		var resp struct {
			Result *ElicitResult `json:"result"`
			Error  *rpcError     `json:"error"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return ElicitResult{}, fmt.Errorf("elicitation reply was not parsed: %w", err)
		}
		if resp.Error != nil {
			return ElicitResult{}, fmt.Errorf("elicitation refused: %s", resp.Error.Message)
		}
		if resp.Result == nil {
			return ElicitResult{}, errors.New("elicitation reply had no result")
		}
		return *resp.Result, nil
	case <-eofCh:
		return ElicitResult{}, io.EOF
	case <-ctx.Done():
		return ElicitResult{}, ctx.Err()
	}
}

// answer returns the reply to one message, or nil where none is owed: a
// notification, or the answer of the client to a request of ours.
func (s *Server) answer(ctx context.Context, line []byte) *reply {
	if !json.Valid(line) {
		return failed(nil, codeParse, "the message is not JSON")
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return failed(nil, codeInvalidRequest, "a message is one JSON object")
	}
	if len(m.ID) == 0 || m.Method == "" {
		return nil
	}
	switch m.Method {
	case "initialize":
		return done(m.ID, s.initialize(m.Params))
	case "ping":
		return done(m.ID, struct{}{})
	case "tools/list":
		return done(m.ID, map[string]any{"tools": s.list()})
	case "tools/call":
		return s.call(ctx, m.ID, m.Params)
	}
	return failed(m.ID, codeNoMethod, "the server has no method "+m.Method)
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var asked struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Elicitation json.RawMessage `json:"elicitation"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(params, &asked)
	elicitRaw := bytes.TrimSpace(asked.Capabilities.Elicitation)
	canElicit := len(elicitRaw) > 0 && !bytes.Equal(elicitRaw, []byte("null"))
	s.mu.Lock()
	s.canElicit = canElicit
	s.mu.Unlock()
	version := Protocols[0]
	if slices.Contains(Protocols, asked.ProtocolVersion) {
		version = asked.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": ServerName, "title": "aacpanel", "version": "1"},
		"instructions":    s.instructions(),
	}
}

// Guide needs no binding and never reads a tool's standing, so it is available
// even when the panel cannot answer a session's start hook.
func Guide(lead string, tools []Tool) string {
	return instructionText(lead, tools, nil, false)
}

func (s *Server) instructions() string {
	var bound *Binding
	if s.Bind != nil {
		if b, err := s.Bind(); err == nil {
			bound = &b
		}
	}
	base := instructionText(s.Lead, s.available(), bound, s.StandingOnly)
	if s.ExtraInstructions == nil {
		return base
	}
	extra := strings.TrimSpace(s.ExtraInstructions())
	if extra == "" {
		return base
	}
	if base == "" {
		return extra
	}
	return base + "\n\n" + extra
}

func instructionText(lead string, tools []Tool, bound *Binding, standingOnly bool) string {
	lines := []string{lead}
	for _, t := range tools {
		var line []string
		if !standingOnly {
			line = append(line, t.Instructions)
		}
		if bound != nil && t.Standing != nil {
			line = append(line, t.Standing(*bound))
		}
		lines = append(lines, strings.Join(slices.DeleteFunc(line, empty), " "))
	}
	return strings.Join(slices.DeleteFunc(lines, empty), "\n")
}

func empty(s string) bool { return s == "" }

func (s *Server) available() []Tool {
	if s.More == nil {
		return s.Tools
	}
	return append(slices.Clone(s.Tools), s.More()...)
}

func (s *Server) list() []any {
	out := make([]any, 0, len(s.Tools))
	for _, t := range s.available() {
		out = append(out, map[string]any{
			"name":        t.Name,
			"title":       t.Title,
			"description": t.Description,
			"inputSchema": nullableSchema(t.InputSchema),
		})
	}
	return out
}

// call runs the tool named in the call. What the tool reports comes back as
// its own result, error or not; only a call of a tool the server does not
// have is an error of the protocol.
func (s *Server) call(ctx context.Context, id json.RawMessage, params json.RawMessage) *reply {
	var c struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(params, &c); err != nil {
		return failed(id, codeInvalidParams, "the call is not parsed: "+err.Error())
	}
	tools := s.available()
	at := slices.IndexFunc(tools, func(t Tool) bool { return t.Name == c.Name })
	if at < 0 {
		return failed(id, codeInvalidParams, fmt.Sprintf("the server has no tool %q", c.Name))
	}
	bind := s.Bind
	if s.Caller != nil {
		bind = s.Caller(c.Meta)
	}
	if raw := bytes.TrimSpace(c.Arguments); len(raw) > 0 && raw[0] == '{' {
		var err error
		c.Arguments, err = withoutNullMembers(c.Arguments)
		if err != nil {
			return failed(id, codeInvalidParams, "the arguments are not parsed: "+err.Error())
		}
	}
	text, isError := tools[at].Call(ctx, bind, c.Arguments)
	return done(id, toolText(text, isError))
}

func toolText(text string, isError bool) map[string]any {
	out := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	if isError {
		out["isError"] = true
	}
	return out
}

func done(id json.RawMessage, result any) *reply {
	return &reply{JSONRPC: "2.0", ID: id, Result: result}
}

func failed(id json.RawMessage, code int, text string) *reply {
	if id == nil {
		id = json.RawMessage("null")
	}
	return &reply{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: text}}
}
