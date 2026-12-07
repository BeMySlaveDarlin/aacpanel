package agy

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	// QuestionHeadRe matches the numbered question header inside agy's Question dialog.
	QuestionHeadRe = regexp.MustCompile(`^Question\s+(\d+)/(\d+):\s*(.+)$`)

	tuiOptionRe = regexp.MustCompile(`^[❯>*]?\s*(\d{1,2})\.\s+(\S.*)$`)

	tuiEffortWords = map[string]bool{
		"low": true, "medium": true, "high": true, "xhigh": true, "max": true,
	}
	tuiModeWords = map[string]bool{
		ModePlan: true, ModeAcceptEdits: true, ModeAuto: true,
	}
)

// TrustDialog describes interactive agy's workspace trust confirmation screen
// when visible. Cursor is 1 when "Yes, I trust this folder" is selected, and 2
// when "No, exit" is selected.
type TrustDialog struct {
	Dir    string
	Cursor int
}

// LastRule returns the index of the last horizontal rule ("────...") at or
// before from, or -1 if none exists.
func LastRule(lines []string, from int) int {
	for i := from; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "────") {
			return i
		}
	}
	return -1
}

// ComposerAt finds interactive agy's boxed composer (a horizontal rule above a
// prompt line and a horizontal rule below it) and returns its inner body, the
// line index of the closing rule, and whether it was found.
//
// Historical user prompts above an open dialog also sit between two horizontal
// rules (the second being the dialog's header rule). Requiring that at most a
// two-line footer appears below the closing rule — never a question header or
// numbered options — keeps both the launcher and the executor from mistaking an
// open dialog for a ready composer.
func ComposerAt(screen string) (body string, endRule int, ok bool) {
	lines := strings.Split(screen, "\n")
	end := LastRule(lines, len(lines)-1)
	if end <= 0 {
		return "", -1, false
	}
	below := 0
	for _, line := range lines[end+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if QuestionHeadRe.MatchString(trimmed) {
			return "", -1, false
		}
		if tuiOptionRe.MatchString(trimmed) {
			return "", -1, false
		}
		below++
	}
	if below > 2 {
		return "", -1, false
	}
	start := LastRule(lines, end-1)
	if start < 0 || end-start > 12 {
		return "", -1, false
	}
	inner := lines[start+1 : end]
	if !promptStarts(inner) {
		return "", -1, false
	}
	for _, line := range inner {
		if strings.HasPrefix(strings.TrimSpace(line), "● ") {
			return "", -1, false
		}
	}
	return strings.Join(inner, "\n"), end, true
}

// ComposerOnScreen reports whether interactive agy's boxed composer is active
// at the bottom of screen.
func ComposerOnScreen(screen string) bool {
	_, _, ok := ComposerAt(screen)
	return ok
}

// WorkingOnScreen reports whether interactive agy is currently running a turn.
// Interactive agy keeps its boxed composer visible while working and displays
// "Working..." above it and "esc to cancel" on the left of its status bar.
func WorkingOnScreen(screen string) bool {
	lines := strings.Split(screen, "\n")
	_, end, ok := ComposerAt(screen)
	if !ok {
		return false
	}
	for _, line := range lines[end+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "esc to cancel") {
			return true
		}
		break
	}
	start := LastRule(lines, end-1)
	for i := start - 1; i >= 0 && start-i <= 4; i-- {
		if strings.Contains(lines[i], "Working...") {
			return true
		}
	}
	return false
}

// ParseStatusBar reads mode, canonical Gemini model id, and effort from
// interactive agy's bottom status bar (e.g. "accept-edits · Gemini 4 Neon · high"
// or "Gemini 4 Neon · low" when in default/ask mode).
func ParseStatusBar(screen string) (mode, model, effort string, ok bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(lines[i])
		if raw == "" {
			continue
		}
		// The status bar sits on the bottom-most non-blank line; its right-hand
		// segment is separated from left-hand hints ("? for shortcuts" or
		// "esc to cancel") by multiple spaces.
		segment := raw
		if idx := strings.LastIndex(raw, "  "); idx >= 0 {
			segment = strings.TrimSpace(raw[idx:])
		}
		parts := strings.Split(segment, " · ")
		for j := range parts {
			parts[j] = strings.TrimSpace(parts[j])
		}
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		if tuiModeWords[parts[0]] {
			mode = parts[0]
			parts = parts[1:]
		} else {
			mode = ModeDefault
		}
		if len(parts) == 0 {
			continue
		}
		if len(parts) >= 2 && tuiEffortWords[strings.ToLower(parts[len(parts)-1])] {
			effort = strings.ToLower(parts[len(parts)-1])
			parts = parts[:len(parts)-1]
		}
		display := strings.Join(parts, " ")
		if id := ModelIDFromDisplay(display); id != "" {
			return mode, id, effort, true
		}
		return "", "", "", false
	}
	return "", "", "", false
}

// ModelIDFromDisplay maps a status-bar model label like "Gemini 4 Neon" to its
// canonical Gemini model id ("gemini-4-neon"), rejecting non-Gemini text.
func ModelIDFromDisplay(display string) string {
	s := strings.TrimSpace(display)
	if s == "" {
		return ""
	}
	if IsGeminiModel(s) {
		base, _ := SplitModelID(s)
		return base
	}
	slug := strings.ToLower(strings.Join(strings.Fields(s), "-"))
	if IsGeminiModel(slug) {
		base, _ := SplitModelID(slug)
		return base
	}
	return ""
}

// ParseTrustDialog recognizes interactive agy's workspace trust confirmation
// screen and reports its directory and cursor position (1 = Yes, 2 = No).
func ParseTrustDialog(screen string) (TrustDialog, bool) {
	if ComposerOnScreen(screen) {
		return TrustDialog{}, false
	}
	var (
		hasQuestion bool
		hasConfirm  bool
		hasYes      bool
		hasNo       bool
		cursor      int
		dir         string
		afterAccess bool
	)
	for _, raw := range strings.Split(screen, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "Accessing workspace:":
			afterAccess = true
		case afterAccess && line != "" && dir == "":
			dir = line
			afterAccess = false
		case line == "Do you trust the contents of this project?":
			hasQuestion = true
		case strings.Contains(line, "Yes, I trust this folder"):
			hasYes = true
			if strings.HasPrefix(line, ">") || strings.HasPrefix(line, "❯") {
				cursor = 1
			}
		case strings.Contains(line, "No, exit"):
			hasNo = true
			if strings.HasPrefix(line, ">") || strings.HasPrefix(line, "❯") {
				cursor = 2
			}
		case strings.Contains(strings.ToLower(line), "enter confirm"):
			hasConfirm = true
		}
	}
	if !hasQuestion || !hasConfirm || !hasYes || !hasNo || cursor == 0 {
		return TrustDialog{}, false
	}
	return TrustDialog{Dir: dir, Cursor: cursor}, true
}

func promptStarts(body []string) bool {
	for _, line := range body {
		rest := strings.TrimLeft(line, " \t")
		if rest == "" {
			continue
		}
		for _, mark := range []string{">", "❯"} {
			if strings.HasPrefix(rest, mark) {
				tail := []rune(rest[len(mark):])
				if len(tail) == 0 || unicode.IsSpace(tail[0]) {
					return true
				}
			}
		}
		return false
	}
	return false
}
