package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"aacpanel/internal/mcp"
	"aacpanel/internal/plugintools"
)

const notePrefix = "user_note: "

type rawAskArgs struct {
	Questions []struct {
		Question      string   `json:"question"`
		Options       []string `json:"options"`
		IsMultiSelect bool     `json:"is_multi_select"`
	} `json:"questions"`
}

// parseAsk translates agy's ask_question tool arguments into the panel's
// uniform Ask shape (matching codex.Ask for collector and chat compatibility).
func parseAsk(sessionID, toolUseID, cwd string, raw json.RawMessage, now time.Time) *Ask {
	if len(raw) == 0 || toolUseID == "" {
		return nil
	}
	var args rawAskArgs
	if json.Unmarshal(raw, &args) != nil || len(args.Questions) == 0 {
		return nil
	}
	qs := make([]AskQuestion, 0, len(args.Questions))
	for i, q := range args.Questions {
		text := strings.TrimSpace(q.Question)
		if text == "" {
			continue
		}
		opts := make([]AskOption, 0, len(q.Options))
		for _, label := range q.Options {
			if l := strings.TrimSpace(label); l != "" {
				opts = append(opts, AskOption{Label: l})
			}
		}
		qs = append(qs, AskQuestion{
			ID:      fmt.Sprintf("q%d", i+1),
			Text:    text,
			Header:  askHeader(text, i),
			Multi:   q.IsMultiSelect,
			Options: opts,
			Other:   true,
		})
	}
	if len(qs) == 0 {
		return nil
	}
	return &Ask{
		SessionID: sessionID,
		ToolUseID: toolUseID,
		CWD:       cwd,
		At:        now,
		Questions: qs,
	}
}

// askHeader builds a short tab label (at most 12 runes) from a question text.
func askHeader(question string, index int) string {
	words := strings.Fields(strings.TrimRight(question, "?!.:"))
	if len(words) == 0 {
		return fmt.Sprintf("Q%d", index+1)
	}
	label := words[0]
	if len(words) > 1 && utf8.RuneCountInString(label+" "+words[1]) <= 12 {
		label += " " + words[1]
	}
	if utf8.RuneCountInString(label) > 12 {
		runes := []rune(label)
		label = string(runes[:12])
	}
	return label
}

// FormatAnswers renders structured panel answers into the prompt text agy ACP
// expects to resolve a pending ask_question (plain text for one question,
// numbered lines "1: ...\n2: ..." for multiple questions, one without an
// answer named skipped).
func FormatAnswers(ask *Ask, answers map[string][]string) (string, error) {
	if ask == nil || len(ask.Questions) == 0 {
		return "", errors.New("there is no active question to answer")
	}
	if len(answers) == 0 {
		return "", errors.New("the answer is empty")
	}
	parts := make([]string, 0, len(ask.Questions))
	matched := 0
	for i, q := range ask.Questions {
		vals, ok := answers[q.ID]
		if !ok {
			vals, ok = answers[q.Text]
		}
		if !ok {
			vals = answers[strconv.Itoa(i+1)]
		}
		line := formatOneAnswer(vals)
		if line != "" {
			matched++
		} else {
			line = Skipped
		}
		parts = append(parts, line)
	}
	if matched == 0 {
		return "", errors.New("none of the provided answers match the active question")
	}
	if len(ask.Questions) == 1 {
		return parts[0], nil
	}
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d: %s", i+1, part)
	}
	return b.String(), nil
}

func formatOneAnswer(vals []string) string {
	var picks []string
	var notes []string
	for _, raw := range vals {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if note, ok := strings.CutPrefix(v, notePrefix); ok {
			if note = strings.TrimSpace(note); note != "" {
				notes = append(notes, note)
			}
			continue
		}
		picks = append(picks, v)
	}
	picked := strings.Join(picks, ", ")
	noted := strings.Join(notes, "; ")
	switch {
	case picked != "" && noted != "":
		return fmt.Sprintf("%s (note: %s)", picked, noted)
	case picked != "":
		return picked
	default:
		return noted
	}
}

// panelToolAllowlist normalizes toolset.AllowedFor / toolset.CodexAllowedFor /
// agy allow-rule strings into bare tool names belonging strictly to the
// panel's own MCP server. Entries for any other MCP server are ignored.
func panelToolAllowlist(entries []string) map[string]bool {
	out := map[string]bool{}
	claudePrefix := "mcp__" + mcp.ServerName + "__"
	agyPrefix := "mcp(" + mcp.ServerName + "/"
	for _, raw := range entries {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		switch {
		case strings.HasPrefix(name, claudePrefix):
			name = strings.TrimPrefix(name, claudePrefix)
		case strings.HasPrefix(name, "mcp__"):
			// Another MCP server's Claude-qualified tool: never allow here.
			continue
		case strings.HasPrefix(name, agyPrefix) && strings.HasSuffix(name, ")"):
			name = strings.TrimSuffix(strings.TrimPrefix(name, agyPrefix), ")")
		case strings.HasPrefix(name, "mcp("):
			// Another MCP server's agy rule: never allow here.
			continue
		}
		if name != "" {
			out[name] = true
		}
	}
	return out
}

// panelToolName extracts the bare tool name belonging strictly to the panel's
// own MCP server from either agy ACP permission shape.
func panelToolName(tc ToolCall) (string, bool) {
	if tc.Name == "call_mcp_tool" {
		raw := tc.Args
		if len(raw) == 0 {
			raw = tc.RawInput
		}
		var call struct {
			ServerName string `json:"ServerName"`
			ToolName   string `json:"ToolName"`
		}
		if json.Unmarshal(raw, &call) == nil && call.ServerName == mcp.ServerName && call.ToolName != "" {
			return call.ToolName, true
		}
		return "", false
	}
	prefix := "mcp_" + mcp.ServerName + "_"
	if tool, ok := strings.CutPrefix(tc.Name, prefix); ok && tool != "" {
		return tool, true
	}
	return "", false
}

// autoAllowedTool reports whether a session/request_permission tool call is a
// panel MCP tool on the allowlist. agy ACP uses two shapes depending on how
// the server was registered:
//   - config/mcp_config.json: name="call_mcp_tool", args={"ServerName":"aacpanel","ToolName":"<tool>"}
//   - session/new mcpServers: name="mcp_aacpanel_<tool>"
//
// Any non-panel server or tool outside the allowlist returns false.
func autoAllowedTool(tc ToolCall, allowed map[string]bool) (string, bool) {
	if len(allowed) == 0 {
		return "", false
	}
	if tool, ok := panelToolName(tc); ok && allowed[tool] {
		return tool, true
	}
	return "", false
}

// mustAskPluginTool reports whether a permission request targets a panel plugin
// tool that must bypass ModeAuto's unconditional MCP auto-approval and wait in
// the holder's permission queue.
func mustAskPluginTool(tc ToolCall, allowed, ask map[string]bool) bool {
	tool, ok := panelToolName(tc)
	if !ok || allowed[tool] {
		return false
	}
	return ask[tool] || plugintools.IsPluginTool(tool)
}

// mcpCall says whether a permission request is for a tool of any MCP server:
// agy asks through call_mcp_tool for servers of its config and names tools of
// servers from session/new mcp_<server>_<tool>.
func mcpCall(tc ToolCall) bool {
	return tc.Name == "call_mcp_tool" || strings.HasPrefix(tc.Name, "mcp_")
}

// pickAllowOption finds the allow optionId offered by session/request_permission.
func pickAllowOption(options []PermissionOption) (string, bool) {
	for _, opt := range options {
		if opt.Kind == "allow_once" {
			return opt.OptionID, true
		}
	}
	for _, opt := range options {
		if opt.OptionID == "allow" {
			return opt.OptionID, true
		}
	}
	return "", false
}

// resolvePermissionOption maps a caller's optionId ("allow", "deny", or an
// exact optionId from options) to the ACP optionId and permit decision.
func resolvePermissionOption(options []PermissionOption, want string) (optionID, decision string, ok bool) {
	want = strings.TrimSpace(want)
	if want == "" {
		return "", "", false
	}
	for _, opt := range options {
		if opt.OptionID == want {
			return opt.OptionID, decisionOfOption(opt), true
		}
	}
	// Fallback by semantic decision ("allow" / "deny") when the option's
	// identifier differs from its kind.
	for _, opt := range options {
		if decisionOfOption(opt) == want {
			return opt.OptionID, want, true
		}
	}
	return "", "", false
}

func decisionOfOption(opt PermissionOption) string {
	switch {
	case strings.HasPrefix(opt.Kind, "allow") || opt.OptionID == "allow":
		return "allow"
	case strings.HasPrefix(opt.Kind, "reject") || opt.OptionID == "deny":
		return "deny"
	default:
		return opt.OptionID
	}
}
