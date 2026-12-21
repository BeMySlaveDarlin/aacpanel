package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"aacpanel/internal/mcp"
)

const (
	defaultRequestTimeout = 15 * time.Second
	minimalPATH           = "/usr/local/bin:/usr/bin:/bin"
	maxRPCMessageBytes    = 8 << 20
	maxStderrBytes        = 16 << 10
	maxToolListPages      = 100
	gracefulStopWait      = 200 * time.Millisecond
)

// ClientOptions configures how a plugin MCP server subprocess is started.
type ClientOptions struct {
	Dir            string
	Command        []string
	ExtraEnv       []string
	RequestTimeout time.Duration
	ClientName     string
	ClientVersion  string
	// CommandWrapper optionally wraps execution of the resolved plugin binary
	// (for example, inside a confined systemd transient unit). When non-nil,
	// onClose is invoked after closing stdin and waiting briefly for exit.
	CommandWrapper func(absDir, binPath string, args, env []string) (cmd *exec.Cmd, onClose func())
}

// InitializeResult holds the subset of MCP initialize output used by the panel.
type InitializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

// MCPToolAnnotations holds tool behavior hints reported by tools/list.
type MCPToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool `json:"openWorldHint,omitempty"`
}

// MCPTool represents one tool returned by tools/list.
type MCPTool struct {
	Name         string              `json:"name"`
	Title        string              `json:"title,omitempty"`
	Description  string              `json:"description,omitempty"`
	InputSchema  map[string]any      `json:"inputSchema,omitempty"`
	OutputSchema map[string]any      `json:"outputSchema,omitempty"`
	Annotations  *MCPToolAnnotations `json:"annotations,omitempty"`
}

// ToolContentBlock represents one content item in a tools/call reply.
type ToolContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ToolCallResult represents the result of tools/call.
type ToolCallResult struct {
	Content           []ToolContentBlock `json:"content"`
	StructuredContent json.RawMessage    `json:"structuredContent,omitempty"`
	IsError           bool               `json:"isError,omitempty"`
}

// ResourceContent represents one item in a resources/read reply.
type ResourceContent struct {
	URI      string         `json:"uri"`
	MIMEType string         `json:"mimeType,omitempty"`
	Text     string         `json:"text,omitempty"`
	Blob     string         `json:"blob,omitempty"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

// ResourceResult represents the result of resources/read.
type ResourceResult struct {
	Contents []ResourceContent `json:"contents"`
}

// RPCError is a JSON-RPC 2.0 error returned by the plugin server.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message)
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type boundedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	orig := len(p)
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = b.buf.Write(p)
	}
	return orig, nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

// Client speaks newline-delimited MCP JSON-RPC 2.0 over a plugin server's stdio.
type Client struct {
	cmd           *exec.Cmd
	pid           int
	stdin         *os.File
	stdinClosed   bool
	stdout        *os.File
	stderr        *boundedBuffer
	reqTimeout    time.Duration
	clientName    string
	clientVersion string

	writeMu sync.Mutex
	nextID  atomic.Int64

	mu      sync.Mutex
	calls   map[string]chan rpcMessage
	closed  bool
	readErr error

	waitDone  chan struct{}
	readDone  chan struct{}
	closeDone chan struct{}
	closeOnce sync.Once
	closeErr  error
	onClose   func()
}

// Start launches the plugin command in its directory with a minimal environment
// and begins reading JSON-RPC frames from stdout. Cancelling ctx terminates the
// entire plugin process group.
func Start(ctx context.Context, opts ClientOptions) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absDir, err := canonicalDir(opts.Dir)
	if err != nil {
		return nil, err
	}
	binPath, args, err := resolveCommand(absDir, opts.Command)
	if err != nil {
		return nil, err
	}
	timeout := opts.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	name := opts.ClientName
	if name == "" {
		name = "aacpanel"
	}
	ver := opts.ClientVersion
	if ver == "" {
		ver = "1"
	}

	env := minimalEnv(opts.ExtraEnv)
	var cmd *exec.Cmd
	var onClose func()
	if opts.CommandWrapper != nil {
		cmd, onClose = opts.CommandWrapper(absDir, binPath, args, env)
		if cmd == nil {
			return nil, errors.New("plugin command wrapper returned nil cmd")
		}
	} else {
		cmd = exec.Command(binPath, args...)
		cmd.Dir = absDir
		cmd.Env = env
		// Put the child in its own process group so Close can terminate helpers it spawned.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("plugin stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("plugin stdout pipe: %w", err)
	}
	stderr := &boundedBuffer{limit: maxStderrBytes}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start plugin server %q: %w", opts.Command[0], err)
	}
	// Close child ends in the parent immediately so EOF propagates when the child exits
	// and cmd.Wait never races Close against readLoop or writeFrame.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}

	c := &Client{
		cmd:           cmd,
		pid:           pid,
		stdin:         stdinW,
		stdout:        stdoutR,
		stderr:        stderr,
		reqTimeout:    timeout,
		clientName:    name,
		clientVersion: ver,
		calls:         make(map[string]chan rpcMessage),
		waitDone:      make(chan struct{}),
		readDone:      make(chan struct{}),
		closeDone:     make(chan struct{}),
		onClose:       onClose,
	}

	go func() {
		_ = cmd.Wait()
		close(c.waitDone)
	}()
	go c.readLoop()
	go func() {
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-c.closeDone:
		}
	}()

	return c, nil
}

func minimalEnv(extra []string) []string {
	env := []string{
		"PATH=" + minimalPATH,
		"LANG=C.UTF-8",
		"TMPDIR=" + os.TempDir(),
	}
	return append(env, extra...)
}

func resolveCommand(absDir string, command []string) (string, []string, error) {
	if len(command) == 0 || command[0] == "" {
		return "", nil, errors.New("server.command is empty")
	}
	cmd0 := command[0]
	if strings.HasPrefix(cmd0, "/") || strings.Contains(cmd0, `\`) {
		return "", nil, fmt.Errorf("server.command[0] %q must be relative to the plugin directory or a bare executable name", cmd0)
	}
	var binPath string
	if strings.Contains(cmd0, "/") || strings.HasPrefix(cmd0, ".") {
		resolved, err := containedRegularFile(absDir, cmd0)
		if err != nil {
			return "", nil, fmt.Errorf("server.command[0]: %w", err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", nil, fmt.Errorf("server.command[0]: %w", err)
		}
		if info.Mode()&0o111 == 0 {
			return "", nil, fmt.Errorf("server.command[0] %q is not executable", cmd0)
		}
		binPath = resolved
	} else {
		found, err := lookInPath(cmd0, minimalPATH)
		if err != nil {
			return "", nil, fmt.Errorf("server.command[0] %q: %w", cmd0, err)
		}
		binPath = found
	}
	return binPath, slices.Clone(command[1:]), nil
}

func lookInPath(file, pathEnv string) (string, error) {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, file)
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("executable not found in minimal PATH (%s)", pathEnv)
}

func (c *Client) readLoop() {
	defer func() {
		_ = c.stdout.Close()
		close(c.readDone)
	}()
	scan := bufio.NewScanner(c.stdout)
	scan.Buffer(make([]byte, 64<<10), maxRPCMessageBytes)
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			c.fail(fmt.Errorf("plugin wrote non-JSON output on stdout: %s", truncateText(string(line), 200)))
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			c.fail(fmt.Errorf("plugin wrote malformed JSON-RPC frame: %w", err))
			return
		}
		hasID := len(msg.ID) > 0 && strings.TrimSpace(string(msg.ID)) != "null"
		switch {
		case msg.Method != "" && hasID:
			// Reply instead of ignoring so a server that calls back cannot hang.
			_ = c.writeFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"error": map[string]any{
					"code":    -32601,
					"message": "client does not implement " + msg.Method,
				},
			})
		case msg.Method != "":
			// Notifications from the server are ignored in stage 1.
		case hasID:
			key := normalizeID(msg.ID)
			c.mu.Lock()
			ch := c.calls[key]
			delete(c.calls, key)
			c.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
	if err := scan.Err(); err != nil {
		c.fail(fmt.Errorf("read plugin stdout: %w", err))
		return
	}
	c.fail(errors.New("plugin server closed stdout"))
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	if c.readErr == nil {
		c.readErr = err
	}
	c.closed = true
	for k, ch := range c.calls {
		close(ch)
		delete(c.calls, k)
	}
	c.mu.Unlock()
}

// Done closes when the plugin server process has exited.
func (c *Client) Done() <-chan struct{} {
	return c.waitDone
}

// Close closes stdin, waits briefly for graceful exit, and kills the plugin
// process group (or invokes the command wrapper's cleanup) if it is still running.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		defer close(c.closeDone)
		c.writeMu.Lock()
		if !c.stdinClosed {
			c.stdinClosed = true
			_ = c.stdin.Close()
		}
		c.writeMu.Unlock()

		timer := time.NewTimer(gracefulStopWait)
		defer timer.Stop()
		select {
		case <-c.waitDone:
		case <-timer.C:
			if c.onClose != nil {
				c.onClose()
				stopTimer := time.NewTimer(gracefulStopWait)
				select {
				case <-c.waitDone:
				case <-stopTimer.C:
					if c.pid > 0 {
						_ = syscall.Kill(-c.pid, syscall.SIGKILL)
					}
					<-c.waitDone
				}
				stopTimer.Stop()
			} else {
				if c.pid > 0 {
					_ = syscall.Kill(-c.pid, syscall.SIGKILL)
				}
				<-c.waitDone
			}
		}
		if c.onClose != nil {
			c.onClose()
		}
		// readLoop owns closing c.stdout; if a detached grandchild still holds the
		// write end open after exit, wake readLoop via deadline instead of closing concurrently.
		readTimer := time.NewTimer(gracefulStopWait)
		select {
		case <-c.readDone:
		case <-readTimer.C:
			_ = c.stdout.SetReadDeadline(time.Now())
			<-c.readDone
		}
		readTimer.Stop()
		c.fail(errors.New("plugin client closed"))
	})
	return c.closeErr
}

// Stderr returns the bounded stderr captured from the plugin process so far.
func (c *Client) Stderr() string {
	return c.stderr.String()
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.reqTimeout)
}

func (c *Client) writeFrame(frame any) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdinClosed {
		return errors.New("plugin stdin closed")
	}
	_, err = c.stdin.Write(data)
	return err
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	id := c.nextID.Add(1)
	idRaw := json.RawMessage(fmt.Sprintf("%d", id))
	key := normalizeID(idRaw)
	ch := make(chan rpcMessage, 1)

	c.mu.Lock()
	if c.closed {
		err := c.readErr
		c.mu.Unlock()
		return c.decorateErr(method, err)
	}
	c.calls[key] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.calls, key)
		c.mu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := c.writeFrame(req); err != nil {
		return c.decorateErr(method, err)
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			c.mu.Lock()
			err := c.readErr
			c.mu.Unlock()
			return c.decorateErr(method, err)
		}
		if msg.Error != nil {
			return fmt.Errorf("%s: %w", method, msg.Error)
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(msg.Result, out); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (c *Client) decorateErr(method string, err error) error {
	if err == nil {
		err = errors.New("connection closed")
	}
	if se := c.stderr.String(); se != "" {
		return fmt.Errorf("%s: %w (stderr: %s)", method, err, truncateText(se, 300))
	}
	return fmt.Errorf("%s: %w", method, err)
}

// Initialize performs the MCP initialize handshake and sends
// notifications/initialized.
func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	var res InitializeResult
	params := map[string]any{
		"protocolVersion": mcp.Protocols[0],
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    c.clientName,
			"version": c.clientVersion,
		},
	}
	if err := c.call(ctx, "initialize", params, &res); err != nil {
		return nil, err
	}
	if err := c.writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}); err != nil {
		return nil, fmt.Errorf("notifications/initialized: %w", err)
	}
	return &res, nil
}

// ListTools fetches every tool advertised by tools/list, following pagination cursors.
func (c *Client) ListTools(ctx context.Context) ([]MCPTool, error) {
	var all []MCPTool
	cursor := ""
	for page := 0; page < maxToolListPages; page++ {
		var params map[string]any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		var res struct {
			Tools      []MCPTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := c.call(ctx, "tools/list", params, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return nil, fmt.Errorf("tools/list exceeded %d pages", maxToolListPages)
}

// CallTool invokes a tool by name with JSON object arguments.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (*ToolCallResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	var res ToolCallResult
	params := map[string]any{
		"name":      name,
		"arguments": args,
	}
	if err := c.call(ctx, "tools/call", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ReadResource reads a resource URI such as ui://plugin/page.
func (c *Client) ReadResource(ctx context.Context, uri string) (*ResourceResult, error) {
	var res ResourceResult
	if err := c.call(ctx, "resources/read", map[string]any{"uri": uri}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ToolRequiredArgs returns the sorted required argument names from a tool's
// inputSchema.
func ToolRequiredArgs(tool MCPTool) []string {
	if tool.InputSchema == nil {
		return nil
	}
	raw, ok := tool.InputSchema["required"]
	if !ok {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		out = slices.Clone(v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

func normalizeID(raw json.RawMessage) string {
	return string(bytes.TrimSpace(raw))
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func jsonNewStrictDecoder(raw []byte) *json.Decoder {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec
}

func marshalJSON(v any) ([]byte, error) {
	return json.Marshal(v)
}
