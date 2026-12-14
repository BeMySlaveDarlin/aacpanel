// Package contourrules validates, formats and exchanges contour-scoped rules
// delivered to every session started in a contour.
package contourrules

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

	// ClearedNotice is delivered once when a live conversation previously saw
	// contour rules and all of them have been disabled or removed.
	ClearedNotice = "Contour rules: none now (all contour rules were disabled or removed)"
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

// ActiveSet is the ordered list of enabled rule texts for a session's contour
// along with a stable digest used to detect live updates without resending.
type ActiveSet struct {
	ContourID int      `json:"contourId,omitempty"`
	Contour   string   `json:"contour,omitempty"`
	Hash      string   `json:"hash,omitempty"`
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

// Hash returns a short digest over the ordered active rule texts, or empty when
// rules is empty. Length-prefixing avoids boundary ambiguity across newlines.
func Hash(rules []string) string {
	if len(rules) == 0 {
		return ""
	}
	h := sha256.New()
	var lenBuf [8]byte
	for _, r := range rules {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(r)))
		_, _ = h.Write(lenBuf[:])
		_, _ = io.WriteString(h, r)
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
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

// FormatBounded formats rules within maxRunes by dropping trailing rules and
// appending a pointer to the contour_rules MCP tool when a client caps hook
// output (such as Codex UserPromptSubmit at 2500 runes).
func FormatBounded(contour string, rules []string, maxRunes int) string {
	if len(rules) == 0 {
		return ""
	}
	full := Format(contour, rules)
	if maxRunes <= 0 || utf8.RuneCountInString(full) <= maxRunes {
		return full
	}
	head := heading(contour) + "Follow these rules in every session of this contour:\n"
	for keep := len(rules) - 1; keep >= 1; keep-- {
		var b strings.Builder
		b.WriteString(head)
		for i := range keep {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(rules[i]))
		}
		omitted := len(rules) - keep
		noun := "rules"
		if omitted == 1 {
			noun = "rule"
		}
		fmt.Fprintf(&b, "... and %d more contour %s omitted (hook size limit); call %s(action=\"list\") to read all.",
			omitted, noun, ToolName)
		candidate := b.String()
		if utf8.RuneCountInString(candidate) <= maxRunes {
			return candidate
		}
	}
	var fallback string
	if contour != "" {
		fallback = fmt.Sprintf("Contour rules (%s, %d active): call %s(action=\"list\") to read all.", contour, len(rules), ToolName)
	} else {
		fallback = fmt.Sprintf("Contour rules (%d active): call %s(action=\"list\") to read all.", len(rules), ToolName)
	}
	if utf8.RuneCountInString(fallback) <= maxRunes {
		return fallback
	}
	short := fmt.Sprintf("Contour rules updated: call %s(action=\"list\").", ToolName)
	if utf8.RuneCountInString(short) <= maxRunes {
		return short
	}
	return trimRunes(short, maxRunes)
}

func heading(contour string) string {
	if contour != "" {
		return fmt.Sprintf("## Contour rules (%s)\n", contour)
	}
	return "## Contour rules\n"
}

func trimRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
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
