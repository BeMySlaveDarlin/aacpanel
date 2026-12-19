// Package plugintools defines naming, policy constants and local panel API
// helpers for exposing contour plugin tools to agent sessions over MCP.
package plugintools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ToolSep separates a plugin instance id from the plugin's declared tool name.
// Built-in panel tools never contain ToolSep, so it distinguishes plugin tools.
const ToolSep = "__"

// Per-tool agent exposure policy values.
const (
	PolicyAllow = "allow"
	PolicyAsk   = "ask"
	PolicyOff   = "off"
)

// LookupRequest asks the local panel service for the plugin tools exposed to
// a session's contour.
type LookupRequest struct {
	Conversation  string `json:"conversation,omitempty"`
	Agent         string `json:"agent,omitempty"`
	ConfigDir     string `json:"configDir,omitempty"`
	CodexHome     string `json:"codexHome,omitempty"`
	AgyHome       string `json:"agyHome,omitempty"`
	Profile       string `json:"profile,omitempty"`
	CWD           string `json:"cwd,omitempty"`
	IncludeSchema bool   `json:"includeSchema,omitempty"`
}

// Tool describes one plugin tool exposed to agents on a contour.
type Tool struct {
	Name        string         `json:"name"`
	InstanceID  string         `json:"instanceId"`
	PluginID    string         `json:"pluginId"`
	PluginName  string         `json:"pluginName,omitempty"`
	Tool        string         `json:"tool"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
	Policy      string         `json:"policy"`
	ReadOnly    bool           `json:"readOnly,omitempty"`
	Changes     bool           `json:"changes,omitempty"`
	Danger      bool           `json:"danger,omitempty"`
}

// LookupResponse lists the active plugin tools exposed to the resolved contour.
type LookupResponse struct {
	ContourID int    `json:"contourId,omitempty"`
	Contour   string `json:"contour,omitempty"`
	Tools     []Tool `json:"tools"`
}

// CallRequest asks the local panel service to invoke an exposed plugin tool on
// behalf of a bound agent session.
type CallRequest struct {
	Conversation string         `json:"conversation,omitempty"`
	Session      string         `json:"session,omitempty"`
	Agent        string         `json:"agent,omitempty"`
	ConfigDir    string         `json:"configDir,omitempty"`
	CodexHome    string         `json:"codexHome,omitempty"`
	AgyHome      string         `json:"agyHome,omitempty"`
	Profile      string         `json:"profile,omitempty"`
	CWD          string         `json:"cwd,omitempty"`
	Name         string         `json:"name"`
	Args         map[string]any `json:"args,omitempty"`
}

// CallResponse carries the MCP tool result returned by the panel service.
type CallResponse struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError,omitempty"`
}

// JoinToolName builds the agent-facing MCP tool name <instance>__<tool>.
func JoinToolName(instanceID, tool string) string {
	return instanceID + ToolSep + tool
}

// SplitToolName splits an agent-facing plugin tool name into instance id and
// plugin tool name.
func SplitToolName(name string) (instanceID, tool string, ok bool) {
	inst, tl, found := strings.Cut(name, ToolSep)
	if !found || inst == "" || tl == "" {
		return "", "", false
	}
	return inst, tl, true
}

// IsPluginTool reports whether name follows the <instance>__<tool> format.
func IsPluginTool(name string) bool {
	_, _, ok := SplitToolName(name)
	return ok
}

// Lookup fetches exposed plugin tools and effective policies for a caller from
// the panel's local listener.
func Lookup(ctx context.Context, panelURL string, req LookupRequest) (LookupResponse, error) {
	var out LookupResponse
	if err := postJSON(ctx, panelURL, "/api/plugins/agent/tools", req, &out); err != nil {
		return LookupResponse{}, err
	}
	if out.Tools == nil {
		out.Tools = []Tool{}
	}
	return out, nil
}

// Call invokes an exposed plugin tool through the panel's local listener.
func Call(ctx context.Context, panelURL string, req CallRequest) (CallResponse, error) {
	var out CallResponse
	if err := postJSON(ctx, panelURL, "/api/plugins/agent/call", req, &out); err != nil {
		return CallResponse{}, err
	}
	return out, nil
}

func postJSON(ctx context.Context, panelURL, path string, in, out any) error {
	base := strings.TrimRight(panelURL, "/")
	if base == "" {
		return errors.New("the panel address is not configured")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("the panel did not answer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, e := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if e != nil {
			return e
		}
		return fmt.Errorf("plugin tools: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
