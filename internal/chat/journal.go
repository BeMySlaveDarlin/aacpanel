package chat

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"aacpanel/internal/taskreg"
)

const (
	// journalFeedPageLimit matches agent/chat/limits.py MAX_LIMIT so a normal
	// conversation fits in a single collector round trip.
	journalFeedPageLimit = 200

	// journalFeedMaxPages bounds pagination over very long conversations.
	journalFeedMaxPages = 50
)

var (
	// Matches the timestamp prefix the executor adds to uploaded files.
	uploadStampRE = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}-(.+)$`)

	// Strips raw <system-reminder> injections if a transcript ever carries one
	// inside a user message.
	systemReminderRE = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

	// Strips a prompt-stamp header block injected ahead of a user prompt.
	promptStampLineRE = regexp.MustCompile(`^\[[A-Z][a-z]{2} \d{2}\.\d{2}\.\d{4} \d{2}:\d{2} [+-]\d{4}\]$`)
)

// Journal fetches the conversation feed from the host collector and builds a
// trimmed session journal suitable for storage with a handoff.
func (c *Client) Journal(ctx context.Context, conversation string) (string, error) {
	if !c.Available() {
		return "", ErrUnavailable
	}
	var pages [][]Item
	var before *int64
	for range journalFeedMaxPages {
		reply, err := c.Feed(ctx, Req{
			Session: conversation,
			Limit:   journalFeedPageLimit,
			Before:  before,
		})
		if err != nil {
			return "", err
		}
		pages = append(pages, reply.Items)
		if !reply.MoreBefore || reply.First == nil {
			break
		}
		if before != nil && *reply.First >= *before {
			break
		}
		next := *reply.First
		before = &next
	}
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	items := make([]Item, 0, total)
	for i := len(pages) - 1; i >= 0; i-- {
		items = append(items, pages[i]...)
	}
	return taskreg.TrimJournal(JournalMessages(items)), nil
}

// JournalMessages filters a chat feed into the messages kept by a handoff
// session journal: the person's messages, the agent's text replies, answered
// questions, and letters from and to other sessions. Tool calls, tool output,
// thinking, and hook or stamp injections are dropped; images and files become
// placeholders with their name.
func JournalMessages(items []Item) []taskreg.JournalMessage {
	out := make([]taskreg.JournalMessage, 0, len(items))
	var pendingShots []string
	for i, item := range items {
		switch item.Role {
		case "shots":
			placeholders := shotPlaceholders(item.Shots)
			if len(placeholders) == 0 {
				continue
			}
			// A "shots" row immediately before a "me" row at the same position
			// belongs to that person message; merge them so the first message
			// keeps both its images and its text.
			if i+1 < len(items) && items[i+1].Role == "me" && items[i+1].State != "withdrawn" &&
				(item.Pos == 0 || items[i+1].Pos == item.Pos) {
				pendingShots = append(pendingShots, placeholders...)
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:         item.At,
				Author:     "person",
				Text:       strings.Join(placeholders, "\n"),
				FromPerson: true,
			})
		case "me":
			shots := pendingShots
			pendingShots = nil
			if item.State == "withdrawn" {
				continue
			}
			body := formatPersonMessage(item.Text, item.Shots, item.Files, shots)
			if body == "" {
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:         item.At,
				Author:     "person",
				Text:       body,
				FromPerson: true,
			})
		case "ai", "plan":
			pendingShots = nil
			body := strings.TrimSpace(item.Text)
			if body == "" {
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:     item.At,
				Author: "assistant",
				Text:   body,
			})
		case "sent":
			pendingShots = nil
			placeholders := filePlaceholders(item.Files)
			if len(placeholders) == 0 {
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:     item.At,
				Author: "assistant",
				Text:   strings.Join(placeholders, "\n"),
			})
		case "asked":
			pendingShots = nil
			body := formatAsked(item.Asked, item.Status)
			if body == "" {
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:     item.At,
				Author: "question",
				Text:   body,
			})
		case "question":
			pendingShots = nil
			body := formatAsyncAsks(item.Asks)
			if body == "" {
				continue
			}
			out = append(out, taskreg.JournalMessage{
				At:     item.At,
				Author: "question",
				Text:   body,
			})
		case "mail":
			pendingShots = nil
			// Only inter-session letters belong in the journal; hook feedback,
			// panel commands, alarms, observers and subagent hand-backs stay out.
			if item.Source != "session" {
				continue
			}
			body := stripInjections(item.Text)
			if body == "" {
				continue
			}
			peer := strings.TrimSpace(item.From)
			if peer == "" {
				peer = "session"
			}
			author := "from " + peer
			if item.Dir == "out" {
				author = "to " + peer
				if why := strings.TrimSpace(item.Undelivered); why != "" {
					body += "\n[undelivered: " + why + "]"
				}
			}
			out = append(out, taskreg.JournalMessage{
				At:     item.At,
				Author: author,
				Text:   body,
			})
		default:
			// Drop tool calls, tool output, thinking, notices, commands, shell
			// runs and other non-dialogue rows.
			pendingShots = nil
		}
	}
	return out
}

func formatPersonMessage(text string, shots []Shot, files []FileRef, leadingShots []string) string {
	cleaned := stripInjections(text)
	byPath := make(map[string]string, len(shots)+len(files))
	var extra []string
	extra = append(extra, leadingShots...)

	for _, shot := range shots {
		ph := "[image: " + shotName(shot) + "]"
		if p := strings.TrimSpace(shot.Path); p != "" {
			byPath[p] = ph
		} else if !slices.Contains(extra, ph) {
			extra = append(extra, ph)
		}
	}
	for _, f := range files {
		ph := "[file: " + fileName(f) + "]"
		if p := strings.TrimSpace(f.Path); p != "" {
			byPath[p] = ph
		} else if !slices.Contains(extra, ph) {
			extra = append(extra, ph)
		}
	}

	placed := map[string]bool{}
	var lines []string
	if cleaned != "" {
		for _, line := range strings.Split(cleaned, "\n") {
			trimmed := strings.TrimSpace(line)
			if ph, ok := byPath[trimmed]; ok {
				lines = append(lines, ph)
				placed[trimmed] = true
				continue
			}
			lines = append(lines, line)
		}
	}
	for _, shot := range shots {
		if p := strings.TrimSpace(shot.Path); p != "" && !placed[p] {
			ph := byPath[p]
			if !slices.Contains(extra, ph) {
				extra = append(extra, ph)
			}
		}
	}
	for _, f := range files {
		if p := strings.TrimSpace(f.Path); p != "" && !placed[p] {
			ph := byPath[p]
			if !slices.Contains(extra, ph) {
				extra = append(extra, ph)
			}
		}
	}

	body := strings.TrimSpace(strings.Join(lines, "\n"))
	if len(extra) == 0 {
		return body
	}
	if body == "" {
		return strings.Join(extra, "\n")
	}
	return strings.Join(extra, "\n") + "\n" + body
}

func shotPlaceholders(shots []Shot) []string {
	out := make([]string, 0, len(shots))
	for _, s := range shots {
		out = append(out, "[image: "+shotName(s)+"]")
	}
	return out
}

func filePlaceholders(files []FileRef) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, "[file: "+fileName(f)+"]")
	}
	return out
}

func shotName(s Shot) string {
	if s.Upload != "" {
		return sentAs(s.Upload)
	}
	if s.Path != "" {
		return sentAs(path.Base(s.Path))
	}
	if s.Media != "" {
		return s.Media
	}
	return "image"
}

func fileName(f FileRef) string {
	if name := strings.TrimSpace(f.Name); name != "" {
		return name
	}
	if f.Path != "" {
		return sentAs(path.Base(f.Path))
	}
	return "file"
}

func sentAs(name string) string {
	if m := uploadStampRE.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return name
}

func formatAsked(asked []Asked, status string) string {
	var parts []string
	for _, q := range asked {
		text := strings.TrimSpace(q.Text)
		if text == "" {
			continue
		}
		var b strings.Builder
		if h := strings.TrimSpace(q.Header); h != "" {
			fmt.Fprintf(&b, "Q (%s): %s", h, text)
		} else {
			fmt.Fprintf(&b, "Q: %s", text)
		}
		var answers []string
		for _, a := range q.Answer {
			if a = strings.TrimSpace(a); a != "" {
				answers = append(answers, a)
			}
		}
		note := strings.TrimSpace(q.Note)
		switch {
		case len(answers) > 0 && note != "":
			fmt.Fprintf(&b, "\nA: %s (%s)", strings.Join(answers, ", "), note)
		case len(answers) > 0:
			fmt.Fprintf(&b, "\nA: %s", strings.Join(answers, ", "))
		case note != "":
			fmt.Fprintf(&b, "\nA: %s", note)
		case strings.TrimSpace(status) != "":
			fmt.Fprintf(&b, "\nA: (%s)", strings.TrimSpace(status))
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n")
}

func formatAsyncAsks(asks []AsyncAsk) string {
	var parts []string
	for _, q := range asks {
		title := strings.TrimSpace(q.Title)
		if title == "" {
			continue
		}
		if len(q.Options) > 0 {
			parts = append(parts, fmt.Sprintf("Q: %s [%s]", title, strings.Join(q.Options, " / ")))
		} else {
			parts = append(parts, "Q: "+title)
		}
	}
	return strings.Join(parts, "\n")
}

func stripInjections(text string) string {
	text = systemReminderRE.ReplaceAllString(text, "")
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	if promptStampLineRE.MatchString(strings.TrimSpace(lines[0])) {
		i := 1
		for i < len(lines) {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "" || isPromptStampLine(trimmed) {
				i++
				continue
			}
			break
		}
		lines = lines[i:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func isPromptStampLine(line string) bool {
	for _, prefix := range []string{"Context:", "Limits:", "Load:", "Alarms:", "Role:", "CONTEXT ", "LIMIT "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}
