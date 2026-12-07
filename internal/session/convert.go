package session

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	"aacpanel/internal/action"
	"aacpanel/internal/mcp"
	"aacpanel/internal/schema"
)

// ConvertName is the tool's name on the panel's MCP server: the model calls it
// mcp__aacpanel__session_convert.
const ConvertName = "session_convert"

// ConvertInstructions is the tool's single-line entry in the server's guide.
const ConvertInstructions = "Use session_convert to switch this session to another agent (claude, codex or agy); " +
	"the panel asks to save a handoff and call session_ready before switching."

// ConvertDescription describes the tool to the model.
const ConvertDescription = "Converts this session to another agent (claude, codex or agy) through the panel, " +
	"keeping its name, directory, parent, role and checklist. The new session uses the target agent's account and " +
	"model from the map. After acceptance, end the turn: the panel asks this session to save a handoff with " +
	"handoff_write and call session_ready, then closes it and opens the target agent pointing at the handoff. " +
	"Active agents, workflows, background commands or observers block conversion; anyway: true overrides that wait " +
	"only on the person's word."

// Convert is the MCP tool that converts the calling session to another agent.
func Convert(h Host) mcp.Tool {
	return mcp.Tool{
		Name:         ConvertName,
		Title:        "Convert this session to another agent",
		Description:  ConvertDescription,
		InputSchema:  convertSchema(),
		Instructions: ConvertInstructions,
		Allowed:      true,
		Call: func(ctx context.Context, bind mcp.Bind, raw json.RawMessage) (string, bool) {
			return convert(ctx, h, bind, raw)
		},
	}
}

// CodexConvert is the same conversion tool exposed to Codex threads.
func CodexConvert(h Host) mcp.Tool {
	return Convert(h)
}

// AgyConvert is the same conversion tool exposed to Gemini (agy) sessions.
func AgyConvert(h Host) mcp.Tool {
	return Convert(h)
}

func convertSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent": map[string]any{
				"type":        "string",
				"enum":        []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy},
				"description": "Target agent to convert this session to: claude, codex or agy (Gemini).",
			},
			"anyway": map[string]any{
				"type":        "boolean",
				"description": "Convert even with agents, workflows, background commands or observers at work; they end. Only on the person's word.",
			},
		},
		"required":             []string{"agent"},
		"additionalProperties": false,
	}
}

func convert(ctx context.Context, h Host, bind mcp.Bind, raw json.RawMessage) (string, bool) {
	var args struct {
		Agent  string `json:"agent"`
		Anyway bool   `json:"anyway"`
	}
	if len(raw) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&args); err != nil {
			return "Nothing was converted: the arguments are not the tool's (" + err.Error() + ").", true
		}
		if d.Decode(new(json.RawMessage)) != io.EOF {
			return "Nothing was converted: the arguments contain more than one value.", true
		}
	}
	if args.Agent != schema.AgentClaude && args.Agent != schema.AgentCodex && args.Agent != schema.AgentAgy {
		return "Nothing was converted: agent must be claude, codex or agy.", true
	}
	b, err := bind()
	if err != nil {
		return "Nothing was converted: " + err.Error(), true
	}
	if b.SessionID == "" {
		return "Nothing was converted: the conversation of this session is not known yet. Call again in a moment.", true
	}
	if !args.Anyway {
		if w := h.atWork(b.SessionID, freshWait); w.any() {
			return waitLine(w, "conversion", "converted"), true
		}
	}
	params := map[string]any{
		"conversation": b.SessionID,
		"agent":        args.Agent,
	}
	if args.Anyway {
		params["anyway"] = true
	}
	got, err := h.act(ctx, string(action.SessionConvert), "", params, letterWait)
	switch {
	case err != nil:
		return "Nothing was converted: " + err.Error() + ".", true
	case got.Late:
		return "The panel has not confirmed the conversion request yet. End the turn or check before retrying.", true
	case !got.Taken:
		return "The panel did not take the conversion: " + got.Said, true
	default:
		return "Conversion accepted: " + got.Said + " End the turn now and wait for the panel to ask for your handoff.", false
	}
}
