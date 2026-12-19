package toolset

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aacpanel/internal/mcp"
	"aacpanel/internal/plugintools"
	"aacpanel/internal/session"
)

const (
	pluginListTimeout      = 4 * time.Second
	pluginPolicyTimeout    = 500 * time.Millisecond
	pluginLiveTimeout      = 2 * time.Second
	elicitArgValueMaxRunes = 200
	elicitPromptMaxRunes   = 1500
)

func pluginConfirmSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			mcp.ConfirmField: map[string]any{
				"type":  "boolean",
				"title": "Allow",
			},
		},
		"required": []string{mcp.ConfirmField},
	}
}

func combineMore(providers ...func() []mcp.Tool) func() []mcp.Tool {
	return func() []mcp.Tool {
		var out []mcp.Tool
		for _, fn := range providers {
			if fn != nil {
				out = append(out, fn()...)
			}
		}
		return out
	}
}

func pluginTools(agent string, lookup func() plugintools.LookupRequest) func() []mcp.Tool {
	var once sync.Once
	var cached []mcp.Tool
	return func() []mcp.Tool {
		once.Do(func() {
			req := lookup()
			req.Agent = agent
			req.IncludeSchema = true
			if req.ConfigDir == "" && req.CodexHome == "" && req.AgyHome == "" && req.CWD == "" && req.Conversation == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), pluginListTimeout)
			defer cancel()
			resp, err := plugintools.Lookup(ctx, session.Here().Panel, req)
			if err != nil {
				return
			}
			for _, pt := range resp.Tools {
				cached = append(cached, makePluginMCPTool(pt))
			}
		})
		return cached
	}
}

func makePluginMCPTool(pt plugintools.Tool) mcp.Tool {
	title := pt.Title
	if title == "" {
		title = pt.Tool
	}
	desc := pt.Description
	if desc == "" {
		desc = title
	}
	if pt.PluginName != "" {
		desc = pt.PluginName + ": " + desc
	}
	schema := pt.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	toolName := pt.Name
	return mcp.Tool{
		Name:        toolName,
		Title:       title,
		Description: desc,
		InputSchema: schema,
		Allowed:     pt.Policy == plugintools.PolicyAllow,
		Call: func(ctx context.Context, bind mcp.Bind, rawArgs json.RawMessage) (string, bool) {
			if bind == nil {
				return "the plugin tool cannot verify its caller", true
			}
			b, err := bind()
			if err != nil {
				return "the plugin tool could not identify its caller: " + err.Error(), true
			}
			args := map[string]any{}
			if trimmed := strings.TrimSpace(string(rawArgs)); trimmed != "" && trimmed != "null" {
				if err := json.Unmarshal(rawArgs, &args); err != nil {
					return "the tool arguments must be a JSON object: " + err.Error(), true
				}
			}
			callReq := plugintools.CallRequest{
				Conversation: b.SessionID,
				Session:      b.Name,
				CWD:          b.Place.Dir,
				Name:         toolName,
				Args:         args,
			}
			switch {
			case b.Codex:
				callReq.Agent = "codex"
				callReq.CodexHome = b.Place.ConfigDir
			case b.Agy:
				callReq.Agent = "agy"
				callReq.AgyHome = b.Place.ConfigDir
			default:
				callReq.Agent = "claude"
				callReq.ConfigDir = b.Place.ConfigDir
			}
			// Codex has no per-tool human reviewer on MCP servers under auto_review,
			// so enforce the live policy here via elicitation/create before calling
			// the panel. Changes to allow/ask/off apply immediately without reconnect.
			if b.Codex {
				ok, msg := checkCodexPluginPolicy(ctx, callReq, pt)
				if !ok {
					return msg, true
				}
			}
			res, err := plugintools.Call(ctx, session.Here().Panel, callReq)
			if err != nil {
				return err.Error(), true
			}
			return res.Text, res.IsError
		},
	}
}

func checkCodexPluginPolicy(ctx context.Context, callReq plugintools.CallRequest, fallback plugintools.Tool) (bool, string) {
	lctx, cancel := context.WithTimeout(ctx, pluginLiveTimeout)
	defer cancel()
	resp, err := plugintools.Lookup(lctx, session.Here().Panel, plugintools.LookupRequest{
		Conversation:  callReq.Conversation,
		Agent:         callReq.Agent,
		CodexHome:     callReq.CodexHome,
		CWD:           callReq.CWD,
		IncludeSchema: false,
	})
	if err != nil {
		return false, "plugin tool policy could not be checked: " + err.Error()
	}
	var cur *plugintools.Tool
	for i := range resp.Tools {
		if resp.Tools[i].Name == callReq.Name {
			cur = &resp.Tools[i]
			break
		}
	}
	if cur == nil {
		return false, fmt.Sprintf("plugin tool %q is disabled for agents in this contour", callReq.Name)
	}
	switch cur.Policy {
	case plugintools.PolicyAllow:
		return true, ""
	case plugintools.PolicyAsk:
		meta := *cur
		if meta.PluginName == "" {
			meta.PluginName = fallback.PluginName
		}
		if meta.Title == "" {
			meta.Title = fallback.Title
		}
		res, err := mcp.Elicit(ctx, formatElicitPrompt(meta, callReq.Args), pluginConfirmSchema())
		if err != nil {
			return false, fmt.Sprintf("confirmation for plugin tool %q failed: %v", callReq.Name, err)
		}
		switch res.Action {
		case "accept":
			if allowed, ok := res.Content[mcp.ConfirmField].(bool); ok && allowed {
				return true, ""
			}
			return false, fmt.Sprintf("plugin tool %q was declined by the person or by the thread's approval policy", callReq.Name)
		case "cancel":
			return false, fmt.Sprintf("plugin tool %q was cancelled by the user", callReq.Name)
		default:
			return false, fmt.Sprintf("plugin tool %q was declined by the person or by the thread's approval policy", callReq.Name)
		}
	default:
		return false, fmt.Sprintf("plugin tool %q is disabled for agents in this contour", callReq.Name)
	}
}

func formatElicitPrompt(t plugintools.Tool, args map[string]any) string {
	var b strings.Builder
	label := t.Name
	if t.Title != "" {
		label = fmt.Sprintf("%s (%s)", t.Title, t.Name)
	}
	fmt.Fprintf(&b, "Allow plugin tool %s?", label)
	if t.Danger {
		b.WriteString(" [danger]")
	} else if t.Changes {
		b.WriteString(" [changes]")
	}
	if len(args) > 0 {
		keys := make([]string, 0, len(args))
		for k := range args {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "\n%s: %s", k, truncateRunes(formatElicitValue(args[k]), elicitArgValueMaxRunes))
		}
	}
	return truncateRunes(b.String(), elicitPromptMaxRunes)
}

func formatElicitValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		x = strings.ReplaceAll(x, "\r\n", " ")
		x = strings.ReplaceAll(x, "\n", " ")
		return strings.ReplaceAll(x, "\r", " ")
	default:
		if raw, err := json.Marshal(x); err == nil {
			return string(raw)
		}
		return fmt.Sprint(x)
	}
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit-1]) + "…"
}

func lookupPluginPolicies(req plugintools.LookupRequest) (allow, ask []string) {
	if req.ConfigDir == "" && req.CodexHome == "" && req.AgyHome == "" && req.CWD == "" {
		return nil, nil
	}
	req.IncludeSchema = false
	ctx, cancel := context.WithTimeout(context.Background(), pluginPolicyTimeout)
	defer cancel()
	resp, err := plugintools.Lookup(ctx, session.Here().Panel, req)
	if err != nil {
		return nil, nil
	}
	for _, t := range resp.Tools {
		switch t.Policy {
		case plugintools.PolicyAllow:
			allow = append(allow, t.Name)
		case plugintools.PolicyAsk:
			ask = append(ask, t.Name)
		}
	}
	return allow, ask
}

// ClaudePluginToolsFor returns Claude-qualified plugin tool allow and ask lists
// for the given account config directory and working directory.
func ClaudePluginToolsFor(configDir, directory string) (allow, ask []string) {
	rawAllow, rawAsk := lookupPluginPolicies(plugintools.LookupRequest{
		Agent:     "claude",
		ConfigDir: configDir,
		CWD:       directory,
	})
	for _, name := range rawAllow {
		allow = append(allow, mcp.Qualified(name))
	}
	for _, name := range rawAsk {
		ask = append(ask, mcp.Qualified(name))
	}
	return allow, ask
}

// CodexToolsFor returns the built-in allowed tools plus all exposed plugin
// tools (both allow and ask) so Codex sets approval_mode = "approve" and lets
// aacpanel-exec -mcp enforce live policy via elicitation/create without double
// prompting.
func CodexToolsFor(codexHome, directory string) []string {
	out := CodexAllowedFor(directory)
	allow, ask := lookupPluginPolicies(plugintools.LookupRequest{
		Agent:     "codex",
		CodexHome: codexHome,
		CWD:       directory,
	})
	out = append(out, allow...)
	out = append(out, ask...)
	return out
}

// AgyToolsFor returns the tools an agy holder auto-approves (built-in plus
// plugin allow tools) and the plugin tools that must always ask the user even
// in auto mode.
func AgyToolsFor(agyHome, directory string) (allowed, ask []string) {
	allowed = AgyAllowedFor(directory)
	pAllow, pAsk := lookupPluginPolicies(plugintools.LookupRequest{
		Agent:   "agy",
		AgyHome: agyHome,
		CWD:     directory,
	})
	allowed = append(allowed, pAllow...)
	return allowed, pAsk
}
