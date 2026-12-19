package action

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"
)

const (
	dialTimeout = 3 * time.Second
	// A reply carries what a session keeps as well as the outcome of an
	// action: its commands with what each does run to tens of kilobytes, and
	// a plugin view or HTML page may run up to several megabytes.
	maxResponse = 8 << 20
)

// ErrUnavailable means the executor does not answer.
var ErrUnavailable = errors.New("executor is unavailable")

// Client is the executor client.
type Client struct {
	path    string
	timeout time.Duration
}

// NewClient prepares a client for the executor socket.
func NewClient(path string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = time.Minute
	}
	return &Client{path: path, timeout: timeout}
}

// Available reports whether the executor answers.
func (c *Client) Available(ctx context.Context) bool {
	return c.Reach(ctx) == nil
}

// Reach reports whether the executor answers, and if not, why.
func (c *Client) Reach(ctx context.Context) error {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.path)
	if err != nil {
		return explainDial(c.path, err)
	}
	conn.Close()
	return nil
}

func explainDial(path string, err error) error {
	switch {
	case errors.Is(err, syscall.EACCES), errors.Is(err, os.ErrPermission):
		return fmt.Errorf("%w: the executor socket %s belongs to another user — the service runs under uid %d, "+
			"check AACP_UID and AACP_GID in .env", ErrUnavailable, path, os.Getuid())
	case errors.Is(err, syscall.ENOENT), errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%w: there is no executor socket %s — aacpanel-exec is not running, "+
			"or AACP_EXEC_DIR in .env points at the wrong directory", ErrUnavailable, path)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("%w: the executor socket %s exists, but nobody listens on it — aacpanel-exec is stopped",
			ErrUnavailable, path)
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

// Kinds asks the executor what it can do.
func (c *Client) Kinds(ctx context.Context) ([]Kind, error) {
	resp, err := c.Do(ctx, Request{Ask: AskKinds})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("the executor did not name its actions: %s", resp.Error)
	}
	return resp.Kinds, nil
}

// Terms asks for the terminals of the panel. The list crosses the socket
// with omitempty, so none at all arrives as nil.
func (c *Client) Terms(ctx context.Context) ([]Term, error) {
	resp, err := c.Do(ctx, Request{Ask: AskTerms})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Terms, nil
}

// CodexModels asks for the models codex offers, through the daemon of the
// contour when one is named, and of the account of codex its contour is bound
// to when it names one. The list crosses the socket with omitempty, so an
// empty catalogue arrives as nil.
func (c *Client) CodexModels(ctx context.Context, contour, account string) ([]CodexModel, error) {
	req := Request{Ask: AskCodexModels, Contour: contour}
	if account != "" {
		req.Account = &AccountRef{Contour: contour, Agent: ResumeCodex, Name: account}
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.CodexModels, nil
}

// AgyModels asks for the Gemini models agy offers on this host.
func (c *Client) AgyModels(ctx context.Context) ([]CodexModel, error) {
	resp, err := c.Do(ctx, Request{Ask: AskAgyModels})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.AgyModels, nil
}

// Processes asks a codex session for the background terminals its turns left
// running. The list crosses the socket with omitempty, so none arrives as nil.
func (c *Client) Processes(ctx context.Context, target string) ([]Process, error) {
	resp, err := c.Do(ctx, Request{Ask: AskProcesses, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Processes, nil
}

// Secrets asks for the secrets the host keeps.
func (c *Client) Secrets(ctx context.Context) (*Secrets, error) {
	resp, err := c.Do(ctx, Request{Ask: AskSecrets})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	if resp.Secrets == nil {
		return nil, errors.New("the executor answered without the list of secrets")
	}
	return resp.Secrets, nil
}

// PluginOp runs a non-journaled plugin host request and preserves typed plugin
// error codes returned by the executor.
func (c *Client) PluginOp(ctx context.Context, op PluginOpRequest) (*PluginOpResponse, error) {
	resp, err := c.Do(ctx, Request{Ask: AskPlugin, PluginOp: &op})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		if resp.Code != "" {
			return nil, &PluginError{
				Code:           resp.Code,
				Message:        resp.Error,
				MissingSecrets: resp.MissingSecrets,
			}
		}
		return nil, fmt.Errorf("%s", resp.Error)
	}
	if resp.PluginOp == nil {
		return nil, errors.New("the executor answered without plugin output")
	}
	return resp.PluginOp, nil
}

// Permission asks which permission prompt a session is standing on.
func (c *Client) Permission(ctx context.Context, target string) (*Permission, error) {
	resp, err := c.Do(ctx, Request{Ask: AskPermission, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Permission, nil
}

// Window asks whether a session has a terminal window open on the host.
func (c *Client) Window(ctx context.Context, target string) (*Window, error) {
	resp, err := c.Do(ctx, Request{Ask: AskWindow, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Window, nil
}

// KeepGuards hands the executor the context guard of every place the map knows.
func (c *Client) KeepGuards(ctx context.Context, guards []Guard) error {
	resp, err := c.Do(ctx, Request{Ask: AskGuards, Guards: guards})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

// Models asks what a session can be switched to.
func (c *Client) Models(ctx context.Context, target string) (*Models, error) {
	resp, err := c.Do(ctx, Request{Ask: AskModels, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Models, nil
}

// Mcp asks a session about its MCP servers; discover asks a codex session for
// them as configured now, which starts every server of the thread anew.
func (c *Client) Mcp(ctx context.Context, target string, discover bool) (*Mcp, error) {
	resp, err := c.Do(ctx, Request{Ask: AskMcp, Target: target, Discover: discover})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Mcp, nil
}

// Status asks a session about itself.
func (c *Client) Status(ctx context.Context, target string) (*Status, error) {
	resp, err := c.Do(ctx, Request{Ask: AskStatus, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Status, nil
}

// Setup asks a session for one of its read-only screens of settings.
func (c *Client) Setup(ctx context.Context, target, part string) (*Setup, error) {
	resp, err := c.Do(ctx, Request{Ask: AskSetup, Target: target, Part: part})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Setup, nil
}

// Do sends a request and waits for the answer.
func (c *Client) Do(ctx context.Context, req Request) (Response, error) {
	if err := req.Validate(); err != nil {
		return Response{}, err
	}

	// The request is encoded before the socket is dialled. A batch of photos
	// is tens of megabytes of JSON, and the executor waits readIdle for the
	// first bytes from the moment it takes the connection: encoding after the
	// dial spends that wait on work of the client's own, and on a loaded host
	// spends all of it.
	var payload bytes.Buffer
	if err := json.NewEncoder(&payload).Encode(req); err != nil {
		return Response{}, fmt.Errorf("encoding the request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, Timeout(req.Kind, c.timeout))
	defer cancel()

	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.path)
	if err != nil {
		return Response{}, explainDial(c.path, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}

	if _, err := conn.Write(payload.Bytes()); err != nil {
		return Response{}, fmt.Errorf("sending the request: %w", err)
	}
	if half, ok := conn.(*net.UnixConn); ok {
		half.CloseWrite()
	}

	var resp Response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponse)).Decode(&resp); err != nil {
		return Response{}, fmt.Errorf("the answer was not parsed: %w", err)
	}
	if resp.ID != "" && resp.ID != req.ID {
		return Response{}, fmt.Errorf("an answer to another request %q instead of %q", resp.ID, req.ID)
	}
	return resp, nil
}

// Commands asks a session which commands it takes.
func (c *Client) Commands(ctx context.Context, target string) (*SessionCommands, error) {
	resp, err := c.Do(ctx, Request{Ask: AskCommands, Target: target})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Commands, nil
}

// Side asks a session a question aside.
func (c *Client) Side(ctx context.Context, target, question string, history []SideTurn) (*Side, error) {
	resp, err := c.Do(ctx, Request{Ask: AskSide, Target: target, Text: question, History: history})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp.Side, nil
}
