package contract

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultLiveModel is the cheapest Gemini model used when -live runs a real turn.
	DefaultLiveModel = "gemini-4-neon-low"
	fastTimeout      = 45 * time.Second
	liveTimeout      = 2 * time.Minute
)

// acpEnv strips graphical display, Claude and hook variables while preserving
// DBUS_SESSION_BUS_ADDRESS (needed for Secret Service auth) and blocking
// browser launches and CLI self-updates during a contract probe.
func acpEnv(own []string) []string {
	dropExact := map[string]bool{
		"DISPLAY": true, "WAYLAND_DISPLAY": true, "KDE_FULL_SESSION": true,
		"XDG_CURRENT_DESKTOP": true, "XDG_SESSION_TYPE": true,
		"DESKTOP_SESSION": true, "CLAUDECODE": true, "AACP_PARENT": true,
	}
	dropPrefix := []string{"CLAUDE_CODE_", "AACP_HOOK_", "QT_"}
	out := make([]string, 0, len(own)+2)
	for _, kv := range own {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || dropExact[k] || k == "BROWSER" || k == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		skip := false
		for _, p := range dropPrefix {
			if strings.HasPrefix(k, p) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "BROWSER=true", "AGY_CLI_DISABLE_AUTO_UPDATE=true")
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

type rpcWire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type acpConn struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	stderr bytes.Buffer

	writeMu sync.Mutex
	closed  bool
	next    atomic.Int64

	mu      sync.Mutex
	calls   map[string]chan rpcWire
	readErr error

	onNotify  func(method string, params json.RawMessage)
	onRequest func(id json.RawMessage, method string, params json.RawMessage)
	done      chan struct{}
}

func startACP(ctx context.Context, program, geminiDir, workDir string,
	onNotify func(string, json.RawMessage),
	onRequest func(json.RawMessage, string, json.RawMessage)) (*acpConn, error) {
	if err := os.MkdirAll(geminiDir, 0o700); err != nil {
		return nil, fmt.Errorf("gemini dir %s: %w", geminiDir, err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, fmt.Errorf("work dir %s: %w", workDir, err)
	}
	cmd := exec.CommandContext(ctx, program, "acp", "--gemini_dir="+geminiDir)
	cmd.Dir = workDir
	cmd.Env = acpEnv(os.Environ())
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c := &acpConn{
		cmd:       cmd,
		in:        in,
		calls:     map[string]chan rpcWire{},
		onNotify:  onNotify,
		onRequest: onRequest,
		done:      make(chan struct{}),
	}
	cmd.Stderr = &c.stderr
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("no agy to ask: %s is not found — name the program with -agy or AACP_AGY", program)
		}
		return nil, fmt.Errorf("%s acp did not start: %w", program, err)
	}
	go c.readLoop(out)
	return c, nil
}

func (c *acpConn) readLoop(out io.Reader) {
	defer close(c.done)
	r := bufio.NewReaderSize(out, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg rpcWire
			if json.Unmarshal(line, &msg) == nil {
				hasID := len(msg.ID) > 0 && strings.TrimSpace(string(msg.ID)) != "null"
				switch {
				case msg.Method != "" && hasID:
					if c.onRequest != nil {
						c.onRequest(msg.ID, msg.Method, msg.Params)
					}
				case msg.Method != "":
					if c.onNotify != nil {
						c.onNotify(msg.Method, msg.Params)
					}
				case hasID:
					key := strings.Trim(strings.TrimSpace(string(msg.ID)), `"`)
					c.mu.Lock()
					ch := c.calls[key]
					delete(c.calls, key)
					c.mu.Unlock()
					if ch != nil {
						ch <- msg
					}
				}
			}
		}
		if err != nil {
			c.mu.Lock()
			c.readErr = err
			for k, ch := range c.calls {
				close(ch)
				delete(c.calls, k)
			}
			c.mu.Unlock()
			return
		}
	}
}

func (c *acpConn) write(obj any) error {
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return errors.New("acp stdin is closed")
	}
	_, err = c.in.Write(append(raw, '\n'))
	return err
}

func (c *acpConn) callRaw(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.next.Add(1)
	key := strconv.FormatInt(id, 10)
	ch := make(chan rpcWire, 1)
	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return nil, fmt.Errorf("agy acp closed before %s: %w", method, err)
	}
	c.calls[key] = ch
	c.mu.Unlock()
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.mu.Lock()
		delete(c.calls, key)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			if s := strings.TrimSpace(c.stderr.String()); s != "" {
				return nil, fmt.Errorf("agy acp ended before %s: %s", method, s)
			}
			return nil, fmt.Errorf("agy acp ended before %s", method)
		}
		if msg.Error != nil {
			return nil, msg.Error
		}
		return msg.Result, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, key)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (c *acpConn) notify(method string, params any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *acpConn) replyResult(id json.RawMessage, result any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (c *acpConn) close() {
	c.writeMu.Lock()
	if !c.closed {
		c.closed = true
		_ = c.in.Close()
	}
	c.writeMu.Unlock()
	waitDone := make(chan struct{})
	go func() {
		_ = c.cmd.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-waitDone
	}
	<-c.done
}

func decodeMap(raw json.RawMessage) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// ProbeFast starts `agy acp --gemini_dir=<geminiDir>` and runs initialize,
// session/new, session/set_config_option (mode=default) and session/close
// without sending any prompt or spending tokens.
func ProbeFast(ctx context.Context, program, geminiDir, workDir string) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, fastTimeout)
	defer cancel()

	conn, err := startACP(ctx, program, geminiDir, workDir, nil, nil)
	if err != nil {
		return nil, err
	}
	defer conn.close()

	initRaw, err := conn.callRaw(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "aacpanel-contract", "version": "1"},
	})
	if err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	initMap, err := decodeMap(initRaw)
	if err != nil {
		return nil, fmt.Errorf("initialize result: %w", err)
	}

	sessRaw, err := conn.callRaw(ctx, "session/new", map[string]any{
		"cwd":        workDir,
		"mcpServers": []any{},
	})
	if err != nil {
		return nil, fmt.Errorf("session/new: %w", err)
	}
	sessMap, err := decodeMap(sessRaw)
	if err != nil {
		return nil, fmt.Errorf("session/new result: %w", err)
	}

	if sid, _ := sessMap["sessionId"].(string); sid != "" {
		// Verify zero-token config change and clean close on the fresh session.
		if _, err := conn.callRaw(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  "mode",
			"value":     "default",
		}); err != nil {
			return nil, fmt.Errorf("session/set_config_option: %w", err)
		}
		_, _ = conn.callRaw(ctx, "session/close", map[string]any{"sessionId": sid})
	}

	snap := &Snapshot{
		Initialize: initMap,
		SessionNew: sessMap,
	}
	snap.Version = snap.Release()
	return snap, nil
}

// ProbeLive runs a single low-cost turn on model (defaulting to
// DefaultLiveModel) against a fresh temporary home, verifying turn streaming
// updates (agent_message_chunk, usage_update), session/set_config_option,
// session/close and session/resume. Any incoming permission request is safely
// rejected. Callers invoke ProbeLive only when -live is explicitly requested.
func ProbeLive(ctx context.Context, program, geminiDir, workDir, model string) ([]Finding, error) {
	if strings.TrimSpace(model) == "" {
		model = DefaultLiveModel
	}
	ctx, cancel := context.WithTimeout(ctx, liveTimeout)
	defer cancel()

	var (
		mu         sync.Mutex
		sawMsg     bool
		sawUsage   bool
		sawUpdates []string
		sawPerm    bool
	)
	var conn *acpConn
	onNotify := func(method string, params json.RawMessage) {
		if method != "session/update" {
			return
		}
		var u struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Size          int64  `json:"size"`
			} `json:"update"`
		}
		if json.Unmarshal(params, &u) != nil || u.Update.SessionUpdate == "" {
			return
		}
		mu.Lock()
		if !slices.Contains(sawUpdates, u.Update.SessionUpdate) {
			sawUpdates = append(sawUpdates, u.Update.SessionUpdate)
		}
		switch u.Update.SessionUpdate {
		case "agent_message_chunk":
			sawMsg = true
		case "usage_update":
			if u.Update.Size > 0 {
				sawUsage = true
			}
		}
		mu.Unlock()
	}
	onRequest := func(id json.RawMessage, method string, params json.RawMessage) {
		if method == "session/request_permission" {
			mu.Lock()
			sawPerm = true
			mu.Unlock()
			var p struct {
				Options []struct {
					OptionID string `json:"optionId"`
					Kind     string `json:"kind"`
				} `json:"options"`
			}
			_ = json.Unmarshal(params, &p)
			opt := ""
			for _, o := range p.Options {
				if o.Kind == "reject_once" {
					opt = o.OptionID
					break
				}
			}
			if opt != "" {
				_ = conn.replyResult(id, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt}})
			} else {
				_ = conn.replyResult(id, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
			}
		}
	}

	var err error
	conn, err = startACP(ctx, program, geminiDir, workDir, onNotify, onRequest)
	if err != nil {
		return nil, err
	}
	defer conn.close()

	if _, err := conn.callRaw(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "aacpanel-contract-live", "version": "1"},
	}); err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	sessRaw, err := conn.callRaw(ctx, "session/new", map[string]any{
		"cwd":        workDir,
		"mcpServers": []any{},
	})
	if err != nil {
		return nil, fmt.Errorf("session/new: %w", err)
	}
	var sess struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(sessRaw, &sess); err != nil || sess.SessionID == "" {
		return nil, fmt.Errorf("session/new returned no sessionId")
	}

	var out []Finding
	if _, err := conn.callRaw(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID,
		"configId":  "model",
		"value":     model,
	}); err != nil {
		out = append(out, Finding{Place: "session/set_config_option", Detail: err.Error(), Red: true})
		return out, nil
	}
	out = append(out, Finding{Place: "session/set_config_option", Detail: "selected model " + model})

	promptRaw, err := conn.callRaw(ctx, "session/prompt", map[string]any{
		"sessionId": sess.SessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "Reply with OK only."}},
	})
	if err != nil {
		out = append(out, Finding{Place: "session/prompt", Detail: err.Error(), Red: true})
		return out, nil
	}
	var pr struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(promptRaw, &pr)
	if pr.StopReason != "end_turn" {
		out = append(out, Finding{Place: "session/prompt", Detail: fmt.Sprintf("stopReason=%q, want end_turn", pr.StopReason), Red: true})
	} else {
		out = append(out, Finding{Place: "session/prompt", Detail: "completed with stopReason=end_turn"})
	}

	mu.Lock()
	msgOK, usageOK, permSeen := sawMsg, sawUsage, sawPerm
	mu.Unlock()
	if !msgOK {
		out = append(out, Finding{Place: "session/update (agent_message_chunk)", Detail: "no assistant text chunk arrived during turn", Red: true})
	} else {
		out = append(out, Finding{Place: "session/update (agent_message_chunk)", Detail: "assistant text chunk arrived"})
	}
	if !usageOK {
		out = append(out, Finding{Place: "session/update (usage_update)", Detail: "no usage_update with context size > 0 arrived", Red: true})
	} else {
		out = append(out, Finding{Place: "session/update (usage_update)", Detail: "usage_update reported context size"})
	}
	if permSeen {
		out = append(out, Finding{Place: "session/request_permission", Detail: "permission request rejected cleanly"})
	}

	// Verify session/close + session/resume on the created conversation without spending another turn.
	if _, err := conn.callRaw(ctx, "session/close", map[string]any{"sessionId": sess.SessionID}); err != nil {
		out = append(out, Finding{Place: "session/close", Detail: err.Error(), Red: true})
		return out, nil
	}
	resRaw, err := conn.callRaw(ctx, "session/resume", map[string]any{
		"sessionId":  sess.SessionID,
		"cwd":        workDir,
		"mcpServers": []any{},
	})
	if err != nil {
		out = append(out, Finding{Place: "session/resume", Detail: err.Error(), Red: true})
		return out, nil
	}
	var resumed struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(resRaw, &resumed)
	if resumed.SessionID != "" && resumed.SessionID != sess.SessionID {
		out = append(out, Finding{Place: "session/resume", Detail: fmt.Sprintf("returned %q, want %q", resumed.SessionID, sess.SessionID), Red: true})
	} else {
		out = append(out, Finding{Place: "session/resume", Detail: "reattached to conversation after close"})
	}
	_, _ = conn.callRaw(ctx, "session/close", map[string]any{"sessionId": sess.SessionID})
	return out, nil
}
