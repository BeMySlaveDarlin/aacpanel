package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// RPCError is a JSON-RPC 2.0 error returned by `agy acp`.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// InitResult is returned by ACP initialize.
type InitResult struct {
	ProtocolVersion   int             `json:"protocolVersion"`
	AgentCapabilities json.RawMessage `json:"agentCapabilities,omitempty"`
	AgentInfo         struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

// SessionResult is returned by session/new, session/resume, session/load and
// session/fork.
type SessionResult struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		AvailableModels []AvailableModel `json:"availableModels"`
		CurrentModelID  string           `json:"currentModelId"`
	} `json:"models,omitempty"`
	Modes *struct {
		CurrentModeID  string       `json:"currentModeId"`
		AvailableModes []ModeOption `json:"availableModes"`
	} `json:"modes,omitempty"`
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
}

// ContentBlock is one item in session/prompt's prompt array.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

// PromptUsage is the per-turn token breakdown returned by session/prompt.
type PromptUsage struct {
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	CachedReadTokens  int64 `json:"cachedReadTokens"`
	CachedWriteTokens int64 `json:"cachedWriteTokens"`
	ThoughtTokens     int64 `json:"thoughtTokens"`
	TotalTokens       int64 `json:"totalTokens"`
}

// PromptResult is returned by session/prompt when a turn finishes or cancels.
type PromptResult struct {
	StopReason string       `json:"stopReason"`
	Usage      *PromptUsage `json:"usage,omitempty"`
}

// SessionInfo is one item returned by session/list.
type SessionInfo struct {
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// ToolCall carries tool metadata in session/update and
// session/request_permission.
type ToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Args       json.RawMessage `json:"args,omitempty"`
	Status     string          `json:"status,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Title      string          `json:"title,omitempty"`
	Locations  []Location      `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
}

// PermissionParams is the params payload of server->client
// session/request_permission.
type PermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCall           `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// UpdateParams is the params payload of server->client session/update.
type UpdateParams struct {
	SessionID string       `json:"sessionId"`
	Update    UpdateDetail `json:"update"`
}

// UpdateDetail decodes the subset of ACP sessionUpdate variants the holder
// tracks. Content stays raw because tool_call_update encodes it as an array
// while agent_message_chunk encodes it as a single ContentBlock object.
type UpdateDetail struct {
	SessionUpdate     string          `json:"sessionUpdate"`
	ConfigOptions     []ConfigOption  `json:"configOptions,omitempty"`
	CurrentModeID     string          `json:"currentModeId,omitempty"`
	AvailableCommands []Command       `json:"availableCommands,omitempty"`
	Title             string          `json:"title,omitempty"`
	Used              int64           `json:"used,omitempty"`
	Size              int64           `json:"size,omitempty"`
	ToolCallID        string          `json:"toolCallId,omitempty"`
	Name              string          `json:"name,omitempty"`
	Args              json.RawMessage `json:"args,omitempty"`
	Status            string          `json:"status,omitempty"`
	Kind              string          `json:"kind,omitempty"`
	RawInput          json.RawMessage `json:"rawInput,omitempty"`
	Content           json.RawMessage `json:"content,omitempty"`
}

// ServerRequest is an incoming JSON-RPC request from `agy acp` that requires a
// response matching ID.
type ServerRequest struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// Client speaks newline-delimited ACP JSON-RPC 2.0 over a child's stdio pipes.
type Client struct {
	in  io.WriteCloser
	out io.Reader

	onNotify  func(method string, params json.RawMessage)
	onRequest func(ServerRequest)

	writeMu sync.Mutex
	closed  bool

	next  atomic.Int64
	mu    sync.Mutex
	calls map[string]chan rpcMessage

	done    chan struct{}
	readErr error
}

// NewClient starts reading ACP messages from stdout immediately. Notifications
// and server requests are delivered on the reader goroutine in wire order, so
// callbacks must never block waiting on a Call.
func NewClient(stdin io.WriteCloser, stdout io.Reader, onNotify func(string, json.RawMessage), onRequest func(ServerRequest)) *Client {
	c := &Client{
		in:        stdin,
		out:       stdout,
		onNotify:  onNotify,
		onRequest: onRequest,
		calls:     map[string]chan rpcMessage{},
		done:      make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *Client) readLoop() {
	defer close(c.done)
	r := bufio.NewReaderSize(c.out, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg rpcMessage
			if json.Unmarshal(line, &msg) == nil {
				c.dispatch(msg)
			}
		}
		if err != nil {
			c.fail(err)
			return
		}
	}
}

func (c *Client) dispatch(msg rpcMessage) {
	hasID := len(msg.ID) > 0 && strings.TrimSpace(string(msg.ID)) != "null"
	switch {
	case msg.Method != "" && hasID:
		if c.onRequest != nil {
			c.onRequest(ServerRequest{ID: msg.ID, Method: msg.Method, Params: msg.Params})
		}
	case msg.Method != "":
		if c.onNotify != nil {
			c.onNotify(msg.Method, msg.Params)
		}
	case hasID:
		key := idKey(msg.ID)
		c.mu.Lock()
		ch := c.calls[key]
		delete(c.calls, key)
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	if c.readErr == nil {
		c.readErr = err
	}
	for k, ch := range c.calls {
		close(ch)
		delete(c.calls, k)
	}
	c.mu.Unlock()
}

// Done closes when the stdout reader stops.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close closes the stdin pipe to `agy acp`.
func (c *Client) Close() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.in.Close()
}

func (c *Client) writeJSON(obj any) error {
	line, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return errors.New("the session is closing and takes no more input")
	}
	_, err = c.in.Write(append(line, '\n'))
	return err
}

// StartCall registers a pending JSON-RPC call and writes the request line to
// stdin synchronously, returning a waiter that collects the matching response.
func (c *Client) StartCall(method string, params any) (func(context.Context, any) error, error) {
	id := c.next.Add(1)
	key := strconv.FormatInt(id, 10)
	ch := make(chan rpcMessage, 1)

	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return nil, fmt.Errorf("agy acp closed before %s: %w", method, err)
	}
	c.calls[key] = ch
	c.mu.Unlock()

	err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		c.mu.Lock()
		delete(c.calls, key)
		c.mu.Unlock()
		return nil, err
	}

	wait := func(ctx context.Context, out any) error {
		select {
		case msg, ok := <-ch:
			if !ok {
				return fmt.Errorf("agy acp ended before it answered %s", method)
			}
			if msg.Error != nil {
				return msg.Error
			}
			if out != nil && len(msg.Result) > 0 {
				if err := json.Unmarshal(msg.Result, out); err != nil {
					return fmt.Errorf("acp %s answer did not parse: %w", method, err)
				}
			}
			return nil
		case <-ctx.Done():
			c.mu.Lock()
			delete(c.calls, key)
			c.mu.Unlock()
			return ctx.Err()
		}
	}
	return wait, nil
}

// Call sends one JSON-RPC request and waits for its matching response or ctx.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	wait, err := c.StartCall(method, params)
	if err != nil {
		return err
	}
	return wait(ctx, out)
}

// Notify sends a JSON-RPC notification without an id.
func (c *Client) Notify(method string, params any) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

// ReplyResult answers an incoming server request with a JSON-RPC result.
func (c *Client) ReplyResult(id json.RawMessage, result any) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

// ReplyError answers an incoming server request with a JSON-RPC error.
func (c *Client) ReplyError(id json.RawMessage, code int, message string) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   RPCError{Code: code, Message: message},
	})
}

// ReplyPermission sends the selected optionId for session/request_permission.
func (c *Client) ReplyPermission(id json.RawMessage, optionID string) error {
	return c.ReplyResult(id, map[string]any{
		"outcome": map[string]any{
			"outcome":  "selected",
			"optionId": optionID,
		},
	})
}

// Initialize performs the ACP protocol handshake.
func (c *Client) Initialize(ctx context.Context) (InitResult, error) {
	var res InitResult
	err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "aacpanel", "version": "1"},
	}, &res)
	return res, err
}

func nonNilServers(servers []MCPServer) []MCPServer {
	if servers == nil {
		return []MCPServer{}
	}
	return servers
}

// NewSession starts a fresh ACP conversation in cwd.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []MCPServer) (SessionResult, error) {
	return c.NewSessionWithMeta(ctx, cwd, mcpServers, nil)
}

// NewSessionWithMeta starts a fresh ACP conversation in cwd with optional
// session metadata (such as disableBuiltInTools on custom agents).
func (c *Client) NewSessionWithMeta(ctx context.Context, cwd string, mcpServers []MCPServer, meta map[string]any) (SessionResult, error) {
	var res SessionResult
	params := map[string]any{
		"cwd":        cwd,
		"mcpServers": nonNilServers(mcpServers),
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	err := c.Call(ctx, "session/new", params, &res)
	return res, err
}

// ResumeSession reattaches to an existing conversation without replaying history.
func (c *Client) ResumeSession(ctx context.Context, sessionID, cwd string, mcpServers []MCPServer) (SessionResult, error) {
	var res SessionResult
	err := c.Call(ctx, "session/resume", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": nonNilServers(mcpServers),
	}, &res)
	return res, err
}

// LoadSession loads an existing conversation with history replay notifications.
func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string, mcpServers []MCPServer) (SessionResult, error) {
	var res SessionResult
	err := c.Call(ctx, "session/load", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": nonNilServers(mcpServers),
	}, &res)
	return res, err
}

// ForkSession forks an existing conversation into a new conversation rooted at
// cwd, carrying its history while rebinding the primary workspace to cwd.
func (c *Client) ForkSession(ctx context.Context, sessionID, cwd string, mcpServers []MCPServer) (SessionResult, error) {
	var res SessionResult
	err := c.Call(ctx, "session/fork", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": nonNilServers(mcpServers),
	}, &res)
	return res, err
}

// Prompt sends a turn of content blocks and waits until the turn finishes.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (PromptResult, error) {
	var res PromptResult
	err := c.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}, &res)
	return res, err
}

// Cancel interrupts the active turn via session/cancel notification.
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// SetConfigOption changes a live ACP select option (model, thought_level, mode).
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error) {
	var res struct {
		ConfigOptions []ConfigOption `json:"configOptions"`
	}
	err := c.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  configID,
		"value":     value,
	}, &res)
	return res.ConfigOptions, err
}

// SetMode changes the permission mode directly via session/set_mode.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.Call(ctx, "session/set_mode", map[string]any{
		"sessionId": sessionID,
		"modeId":    modeID,
	}, nil)
}

// CloseSession tells agy acp to close the conversation cleanly.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "session/close", map[string]any{
		"sessionId": sessionID,
	}, nil)
}

// ListSessions lists conversations known to this agy home for cwd.
func (c *Client) ListSessions(ctx context.Context, cwd string) ([]SessionInfo, error) {
	var res struct {
		Sessions []SessionInfo `json:"sessions"`
	}
	err := c.Call(ctx, "session/list", map[string]any{"cwd": cwd}, &res)
	if res.Sessions == nil {
		res.Sessions = []SessionInfo{}
	}
	return res.Sessions, err
}

// idKey normalizes JSON-RPC ids (string or number) to a stable map key.
func idKey(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return trimmed
}

// isQuotaError reports whether an ACP RPC error looks like an exhausted quota
// or rate limit (HTTP 429 / RESOURCE_EXHAUSTED).
func isQuotaError(err error) bool {
	if err == nil {
		return false
	}
	return isQuotaMessage(err.Error())
}

// isQuotaMessage reports whether an error string indicates an exhausted quota
// or rate limit (HTTP 429 / RESOURCE_EXHAUSTED), whether from an ACP RPC error
// or from a PLANNER_RESPONSE ERROR step in transcript_full.jsonl.
func isQuotaMessage(msg string) bool {
	low := strings.ToLower(msg)
	for _, needle := range []string{"resource_exhausted", "quota", "rate limit", "too many requests", "429"} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}
