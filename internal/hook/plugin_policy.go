package hook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/mcp"
	"aacpanel/internal/plugintools"
)

const pluginPolicyMatcher = "mcp__" + mcp.ServerName + "__.*__.*"

var pluginPolicyWait = 2 * time.Second

func checkPluginPolicy(_ string, payload []byte, _ time.Time) Reply {
	var p struct {
		ToolName  string `json:"tool_name"`
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
	}
	if json.Unmarshal(payload, &p) != nil || p.ToolName == "" {
		return Reply{}
	}
	bare, ok := strings.CutPrefix(p.ToolName, mcp.Qualified(""))
	if !ok || !plugintools.IsPluginTool(bare) {
		return Reply{}
	}
	configDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if configDir == "" && p.SessionID != "" {
		dir := hostcfg.Load().StateDir
		state := readState(filepath.Join(dir, "state.json"))
		if sess := sessionOf(state, p.SessionID); sess != nil {
			configDir, _ = sess["configDir"].(string)
		}
	}
	if configDir != "" {
		if resolved, ok := contourhome.HomeOf(configDir); ok {
			configDir = resolved
		}
		configDir = filepath.Clean(configDir)
	}
	cwd := strings.TrimSpace(p.CWD)
	if cwd == "" {
		cwd = strings.TrimSpace(os.Getenv("CLAUDE_PROJECT_DIR"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginPolicyWait)
	defer cancel()
	resp, err := plugintools.Lookup(ctx, hostcfg.PanelURL(), plugintools.LookupRequest{
		Conversation:  p.SessionID,
		Agent:         "claude",
		ConfigDir:     configDir,
		CWD:           cwd,
		IncludeSchema: false,
	})
	if err != nil {
		return Reply{Ask: "plugin tool policy could not be checked; asking for confirmation"}
	}
	for _, t := range resp.Tools {
		if t.Name != bare {
			continue
		}
		switch t.Policy {
		case plugintools.PolicyAllow:
			return Reply{Allow: "allowed by plugin tool policy"}
		case plugintools.PolicyAsk:
			return Reply{Ask: "confirmation required by plugin tool policy"}
		default:
			return Reply{Deny: "plugin tool is disabled for agents in this contour"}
		}
	}
	return Reply{Deny: "plugin tool is disabled for agents in this contour"}
}
