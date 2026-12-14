package contourrules

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"aacpanel/internal/mcp"
)

const toolCallTimeout = 10 * time.Second

// Tool is the contour_rules MCP tool served to Claude, Codex and Gemini
// sessions for managing rules of their own contour.
func Tool(panelURL string) mcp.Tool {
	return mcp.Tool{
		Name:        ToolName,
		Title:       "Contour rules",
		Description: "Manage the rules of the calling session's own contour. Active rules are injected into every new Claude, Codex and Gemini session started in that contour. Actions: list, add, update, delete, move. Only the calling session's own contour can be modified.",
		Instructions: ToolName + ": list, add, update, delete or reorder the rules of your own contour " +
			"(injected into every new session of this contour); only your own contour may be changed.",
		InputSchema: InputSchema(),
		Allowed:     true,
		Call: func(ctx context.Context, bind mcp.Bind, args json.RawMessage) (string, bool) {
			return callTool(ctx, panelURL, bind, args)
		},
	}
}

// InputSchema returns the JSON Schema for contour_rules arguments without
// empty enum choices so strict clients (such as Gemini) accept it.
func InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"list", "add", "update", "delete", "move"},
				"description": "Operation to perform on your own contour's rules.",
			},
			"id": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"description": "Rule ID (required for update, delete and move).",
			},
			"text": map[string]any{
				"type":        "string",
				"maxLength":   MaxText,
				"description": "Rule text, 1-500 characters (required for add, optional for update).",
			},
			"enabled": map[string]any{
				"type":        "boolean",
				"description": "Whether the rule is active in new sessions (optional for add, defaults to true; optional for update).",
			},
			"position": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"description": "1-based position in the contour's rule list (required for move, optional for add).",
			},
		},
		"required":             []string{"action"},
		"additionalProperties": false,
	}
}

type toolViewRule struct {
	Position  int    `json:"position"`
	ID        int    `json:"id"`
	Text      string `json:"text"`
	Enabled   bool   `json:"enabled"`
	Author    string `json:"author"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type toolView struct {
	Contour string         `json:"contour"`
	Rule    *toolViewRule  `json:"rule,omitempty"`
	Rules   []toolViewRule `json:"rules"`
}

func callTool(ctx context.Context, panelURL string, bind mcp.Bind, raw json.RawMessage) (string, bool) {
	b, err := bind()
	if err != nil {
		return "Contour rules caller is not known: " + err.Error(), true
	}
	if b.SessionID == "" {
		return "Contour rules require a bound conversation.", true
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var in struct {
		Action   string  `json:"action"`
		ID       *int    `json:"id"`
		Text     *string `json:"text"`
		Enabled  *bool   `json:"enabled"`
		Position *int    `json:"position"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return "Contour rules arguments were not parsed: " + err.Error(), true
	}

	req := ToolRequest{
		Conversation: b.SessionID,
		Action:       strings.TrimSpace(in.Action),
	}
	switch req.Action {
	case "list":
	case "add":
		if in.Text == nil {
			return "Contour rules add requires text.", true
		}
		clean, err := CleanText(*in.Text)
		if err != nil {
			return "Contour rules add rejected text: " + err.Error(), true
		}
		if in.Position != nil && *in.Position < 1 {
			return "Contour rules position must be at least 1.", true
		}
		req.Text = &clean
		req.Enabled = in.Enabled
		req.Position = in.Position
	case "update":
		if in.ID == nil || *in.ID <= 0 {
			return "Contour rules update requires a positive id.", true
		}
		if in.Text == nil && in.Enabled == nil {
			return "Contour rules update requires text and/or enabled.", true
		}
		req.ID = *in.ID
		if in.Text != nil {
			clean, err := CleanText(*in.Text)
			if err != nil {
				return "Contour rules update rejected text: " + err.Error(), true
			}
			req.Text = &clean
		}
		req.Enabled = in.Enabled
	case "delete":
		if in.ID == nil || *in.ID <= 0 {
			return "Contour rules delete requires a positive id.", true
		}
		req.ID = *in.ID
	case "move":
		if in.ID == nil || *in.ID <= 0 {
			return "Contour rules move requires a positive id.", true
		}
		if in.Position == nil || *in.Position < 1 {
			return "Contour rules move requires position >= 1.", true
		}
		req.ID = *in.ID
		req.Position = in.Position
	default:
		return fmt.Sprintf("Unknown contour_rules action %q; expected list, add, update, delete or move.", in.Action), true
	}

	waitCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	resp, err := CallTool(waitCtx, panelURL, req)
	if err != nil {
		return err.Error(), true
	}
	out := toolView{
		Contour: resp.Contour,
		Rules:   make([]toolViewRule, 0, len(resp.Rules)),
	}
	posByID := make(map[int]int, len(resp.Rules))
	for i, r := range resp.Rules {
		pos := i + 1
		posByID[r.ID] = pos
		out.Rules = append(out.Rules, viewRule(r, pos))
	}
	if resp.Rule != nil {
		v := viewRule(*resp.Rule, posByID[resp.Rule.ID])
		out.Rule = &v
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "Contour rules reply failed to encode: " + err.Error(), true
	}
	return string(encoded), false
}

func viewRule(r Rule, pos int) toolViewRule {
	return toolViewRule{
		Position:  pos,
		ID:        r.ID,
		Text:      r.Text,
		Enabled:   r.Enabled,
		Author:    r.Author,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}
