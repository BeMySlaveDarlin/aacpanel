// Package contourrules validates, formats and exchanges contour-scoped rules
// delivered to every session started in a contour.
package contourrules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	// ToolName is the name of the contour rules MCP tool on the panel server.
	ToolName = "contour_rules"

	// MaxText bounds a single rule in runes so rules remain concise in prompts.
	MaxText = 500
	// MaxPerContour caps the total number of stored rules (active or disabled)
	// inside one contour.
	MaxPerContour = 50
	// MaxEnabledChars caps total runes across active rules of one contour so
	// session startup injection stays bounded across all vendors.
	MaxEnabledChars = 8000
)

// Rule is one rule stored on a contour.
type Rule struct {
	ID        int    `json:"id"`
	ProfileID int    `json:"profileId"`
	Sort      int    `json:"sort"`
	Text      string `json:"text"`
	Enabled   bool   `json:"enabled"`
	Author    string `json:"author"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

// ActiveSet is the ordered list of enabled rule texts injected into a session
// starting in the resolved contour.
type ActiveSet struct {
	ContourID int      `json:"contourId,omitempty"`
	Contour   string   `json:"contour,omitempty"`
	Rules     []string `json:"rules"`
}

// SessionLookup asks the panel service which active contour rules belong to a
// starting or live session.
type SessionLookup struct {
	Conversation string `json:"conversation,omitempty"`
	Agent        string `json:"agent,omitempty"`
	ConfigDir    string `json:"configDir,omitempty"`
	CodexHome    string `json:"codexHome,omitempty"`
	AgyHome      string `json:"agyHome,omitempty"`
	Profile      string `json:"profile,omitempty"`
	CWD          string `json:"cwd,omitempty"`
}

// ToolRequest is sent by the panel's MCP server to manage contour rules on
// behalf of the calling session's own contour.
type ToolRequest struct {
	Conversation string  `json:"conversation"`
	Action       string  `json:"action"`
	ID           int     `json:"id,omitempty"`
	Text         *string `json:"text,omitempty"`
	Enabled      *bool   `json:"enabled,omitempty"`
	Position     *int    `json:"position,omitempty"`
}

// ToolResponse is returned by the panel service to the MCP tool.
type ToolResponse struct {
	Contour string `json:"contour"`
	Rule    *Rule  `json:"rule,omitempty"`
	Rules   []Rule `json:"rules"`
}

// CleanText trims surrounding whitespace, normalizes CRLF to LF and checks
// that a rule text is non-empty, holds no NUL bytes and fits within MaxText.
func CleanText(raw string) (string, error) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.ContainsRune(s, '\x00') {
		return "", errors.New("the rule text holds a NUL byte")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("the rule text is empty")
	}
	if utf8.RuneCountInString(s) > MaxText {
		return "", fmt.Errorf("the rule text is longer than %d characters", MaxText)
	}
	return s, nil
}

// Format renders active contour rules as a markdown section for session context.
func Format(contour string, rules []string) string {
	if len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(heading(contour))
	b.WriteString("Follow these rules in every session of this contour:\n")
	for i, rule := range rules {
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(rule))
	}
	return strings.TrimRight(b.String(), "\n")
}

func heading(contour string) string {
	if contour != "" {
		return fmt.Sprintf("## Contour rules (%s)\n", contour)
	}
	return "## Contour rules\n"
}

// Lookup fetches active contour rules for a starting or live session from the panel.
func Lookup(ctx context.Context, panelURL string, req SessionLookup) (ActiveSet, error) {
	var out ActiveSet
	if err := postJSON(ctx, panelURL, "/api/contour-rules/session", req, &out); err != nil {
		return ActiveSet{}, err
	}
	if out.Rules == nil {
		out.Rules = []string{}
	}
	return out, nil
}

// CallTool executes a contour_rules operation on the panel service.
func CallTool(ctx context.Context, panelURL string, req ToolRequest) (ToolResponse, error) {
	var out ToolResponse
	if err := postJSON(ctx, panelURL, "/api/contour-rules/tool", req, &out); err != nil {
		return ToolResponse{}, err
	}
	if out.Rules == nil {
		out.Rules = []Rule{}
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
		return fmt.Errorf("contour rules: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
