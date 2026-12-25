package sdk

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// BuildTaskChip builds the single-segment contour chip payload shared by task-board
// plugins. It turns ok when total > 0 and bad when any counted task is overdue.
func BuildTaskChip(icon string, total, overdue int, view string, stale bool) (string, map[string]any) {
	tone := "idle"
	if total > 0 {
		tone = "ok"
	}
	if overdue > 0 {
		tone = "bad"
	}
	data := map[string]any{
		"tone": tone,
		"segments": []map[string]any{
			{
				"icon":  icon,
				"value": CapChipValue(total),
				"tone":  tone,
				"view":  view,
			},
		},
	}
	summary := fmt.Sprintf("%d tasks", total)
	if overdue > 0 {
		summary += fmt.Sprintf(" (%d overdue)", overdue)
	}
	if stale {
		summary += " (stale; rate limited)"
	}
	return summary, data
}

// MakeBadge constructs a panel badge object, omitting empty tone or icon fields.
func MakeBadge(label, tone, icon string) map[string]any {
	b := map[string]any{"label": label}
	if tone != "" {
		b["tone"] = tone
	}
	if icon != "" {
		b["icon"] = icon
	}
	return b
}

// MakeRelations constructs the shared relations block linking a row or card back
// to a contour repository, git branch, external ticket key, and session prompt.
func MakeRelations(repo, branch, sessionPrompt string, keySources ...string) map[string]any {
	rel := map[string]any{
		"repo":          repo,
		"sessionPrompt": sessionPrompt,
	}
	if branch != "" {
		rel["branch"] = branch
	}
	if key := ExtractExternalKey(keySources...); key != "" {
		rel["externalKey"] = key
	}
	return rel
}

// ListItem holds one row of a plugin list view before serialization.
type ListItem struct {
	ID        string
	Title     string
	Subtitle  string
	Group     string
	Badges    []map[string]any
	URL       string
	OpenArgs  map[string]any
	Actions   []map[string]any
	Relations map[string]any
	UpdatedAt string
}

// Map converts a ListItem to the list.schema.json object shape.
func (it ListItem) Map() map[string]any {
	m := map[string]any{
		"id":    it.ID,
		"title": it.Title,
	}
	if it.Subtitle != "" {
		m["subtitle"] = it.Subtitle
	}
	if it.Group != "" {
		m["group"] = it.Group
	}
	if len(it.Badges) > 0 {
		m["badges"] = it.Badges
	}
	if it.URL != "" {
		m["url"] = it.URL
	}
	if len(it.OpenArgs) > 0 {
		m["openArgs"] = it.OpenArgs
	}
	if len(it.Actions) > 0 {
		m["actions"] = it.Actions
	}
	if len(it.Relations) > 0 {
		m["relations"] = it.Relations
	}
	if it.UpdatedAt != "" {
		m["updatedAt"] = it.UpdatedAt
	}
	return m
}

// SortListItemsDesc sorts items newest-first by UpdatedAt, breaking ties by ID.
func SortListItemsDesc(items []ListItem) {
	slices.SortFunc(items, func(a, b ListItem) int {
		if c := strings.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// BuildListView converts ListItem rows into a list.schema.json payload.
func BuildListView(title, emptyText string, items []ListItem) map[string]any {
	rows := make([]map[string]any, len(items))
	for i, it := range items {
		rows[i] = it.Map()
	}
	return map[string]any{
		"title":     title,
		"emptyText": emptyText,
		"items":     rows,
	}
}

// EventRow holds one event entry before sorting into a poll_events payload.
type EventRow struct {
	At   string
	Key  string
	Item map[string]any
}

// BuildEventsResult sorts events newest-first by At (breaking ties by Key) and
// wraps them in the events.schema.json CallResult payload.
func BuildEventsResult(rows []EventRow) *CallResult {
	slices.SortFunc(rows, func(a, b EventRow) int {
		if c := strings.Compare(b.At, a.At); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	events := make([]map[string]any, len(rows))
	for i, r := range rows {
		events[i] = r.Item
	}
	return StructuredResult(fmt.Sprintf("%d events", len(events)), map[string]any{"events": events})
}

// ParseDiffHunk parses a unified diff hunk into structured card snippet lines.
func ParseDiffHunk(hunk string) []map[string]any {
	if strings.TrimSpace(hunk) == "" {
		return nil
	}
	lines := strings.Split(hunk, "\n")
	newLine := 0
	var out []map[string]any
	for _, raw := range lines {
		if strings.HasPrefix(raw, "@@") {
			newLine = parseHunkNewStart(raw)
			continue
		}
		if raw == "" {
			continue
		}
		kind := "ctx"
		text := raw
		lineNum := 0
		switch raw[0] {
		case '+':
			kind = "add"
			text = raw[1:]
			lineNum = newLine
			newLine++
		case '-':
			kind = "del"
			text = raw[1:]
		case ' ':
			text = raw[1:]
			lineNum = newLine
			newLine++
		default:
			continue
		}
		entry := map[string]any{"kind": kind, "text": text}
		if lineNum > 0 {
			entry["line"] = lineNum
		}
		out = append(out, entry)
	}
	return out
}

func parseHunkNewStart(header string) int {
	idx := strings.Index(header, "+")
	if idx < 0 {
		return 0
	}
	rest := header[idx+1:]
	end := strings.IndexAny(rest, ", ")
	if end >= 0 {
		rest = rest[:end]
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return n
}
