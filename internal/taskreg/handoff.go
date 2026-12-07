package taskreg

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// JournalMessageMaxRunes bounds each message body in a handoff journal.
	JournalMessageMaxRunes = 1200

	// JournalMaxRunes bounds the entire rendered handoff journal.
	JournalMaxRunes = 40000

	// JournalCutMark marks where a message body was cut at JournalMessageMaxRunes.
	JournalCutMark = "… [cut]"

	// JournalFeedTimeout bounds how long handoff_write waits on the host
	// collector for the conversation feed and repository branch.
	JournalFeedTimeout = 5 * time.Second

	// ReasonOwn marks a handoff written on the session's own initiative rather
	// than in response to a panel save request.
	ReasonOwn = "own"
)

// HandoffIntent formats the opening message that points a new context at a
// saved handoff. Restart, reset and conversion share this wording so every
// transfer delivers the same handoff scheme through handoff_read.
func HandoffIntent(title, key string) string {
	return fmt.Sprintf("Continue from the handoff “%s”: read it with handoff_read key=%s, then take its next step.", title, key)
}

// TransferStamp records who wrote a handoff, where, when and why.
type TransferStamp struct {
	Session      string    `json:"session"`
	Conversation string    `json:"conversation,omitempty"`
	Agent        string    `json:"agent,omitempty"`
	Contour      string    `json:"contour,omitempty"`
	Account      string    `json:"account,omitempty"`
	Model        string    `json:"model,omitempty"`
	Role         string    `json:"role,omitempty"`
	CWD          string    `json:"cwd,omitempty"`
	Branch       string    `json:"branch,omitempty"`
	WrittenAt    time.Time `json:"writtenAt"`
	Reason       string    `json:"reason"`
}

// HandoffRead is what a new context receives from handoff_read, in order:
// 1. the handoff as written (title, next step, markdown, tasks),
// 2. the transfer stamp (when captured),
// 3. the trimmed session journal (when captured).
type HandoffRead struct {
	toolHandoffRef
	Next     string             `json:"next,omitempty"`
	Markdown string             `json:"markdown"`
	Tasks    map[string][]int64 `json:"tasks"`
	Stamp    *TransferStamp     `json:"stamp,omitempty"`
	Journal  string             `json:"journal,omitempty"`
}

// ComposeHandoff builds the document a new context receives from handoff_read.
// Changing the transfer handoff scheme happens here without touching restart,
// reset or conversion paths. Handoffs without a stamp or journal keep the same
// shape as before.
func ComposeHandoff(h Handoff) (HandoffRead, error) {
	var tasks map[string][]int64
	if len(h.Tasks) > 0 && string(h.Tasks) != "null" {
		if err := json.Unmarshal(h.Tasks, &tasks); err != nil {
			return HandoffRead{}, err
		}
	}
	return HandoffRead{
		toolHandoffRef: handoffRef(h),
		Next:           h.Next,
		Markdown:       Markdown(h.Body),
		Tasks:          tasks,
		Stamp:          h.Stamp,
		Journal:        h.Journal,
	}, nil
}

// JournalMessage is one conversation entry retained for a handoff journal.
type JournalMessage struct {
	At         string
	Author     string
	Text       string
	FromPerson bool
}

// UnavailableJournal formats the journal note stored when the conversation feed
// could not be captured during handoff_write.
func UnavailableJournal(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "Journal not captured: the conversation feed was unavailable."
	}
	return "Journal not captured: " + reason
}

// TrimJournal renders messages into a bounded journal using the package
// defaults: each message body is cut to JournalMessageMaxRunes, the person's
// first message is always kept, and newest messages fill the remaining
// JournalMaxRunes budget with a line reporting how many messages were omitted.
func TrimJournal(messages []JournalMessage) string {
	return trimJournalWith(messages, JournalMessageMaxRunes, JournalMaxRunes)
}

func trimJournalWith(messages []JournalMessage, msgLimit, totalBudget int) string {
	if msgLimit <= 0 || totalBudget <= 0 || len(messages) == 0 {
		return ""
	}
	entries := make([]string, 0, len(messages))
	entryLens := make([]int, 0, len(messages))
	firstPerson := -1
	for _, m := range messages {
		line := formatJournalEntry(m, msgLimit)
		if line == "" {
			continue
		}
		if m.FromPerson && firstPerson < 0 {
			firstPerson = len(entries)
		}
		entries = append(entries, line)
		entryLens = append(entryLens, utf8.RuneCountInString(line))
	}
	n := len(entries)
	if n == 0 {
		return ""
	}

	const sep = "\n\n"
	const sepLen = 2

	// Precompute suffix sums of entry rune lengths so candidate budgets check in O(1).
	suffixSum := make([]int, n+1)
	for i := n - 1; i >= 0; i-- {
		suffixSum[i] = suffixSum[i+1] + entryLens[i]
	}

	fullLen := suffixSum[0] + (n-1)*sepLen
	if fullLen <= totalBudget {
		return strings.Join(entries, sep)
	}

	selectionLen := func(tailStart int) int {
		parts := 0
		total := 0
		add := func(l int) {
			if parts > 0 {
				total += sepLen
			}
			total += l
			parts++
		}
		if firstPerson < 0 || tailStart <= firstPerson {
			if tailStart > 0 {
				add(utf8.RuneCountInString(omittedLine(tailStart)))
			}
			if tailStart < n {
				count := n - tailStart
				if parts > 0 {
					total += sepLen
				}
				total += suffixSum[tailStart] + (count-1)*sepLen
				parts += count
			}
			return total
		}
		if firstPerson > 0 {
			add(utf8.RuneCountInString(omittedLine(firstPerson)))
		}
		add(entryLens[firstPerson])
		if gap := tailStart - firstPerson - 1; gap > 0 {
			add(utf8.RuneCountInString(omittedLine(gap)))
		}
		if tailStart < n {
			count := n - tailStart
			if parts > 0 {
				total += sepLen
			}
			total += suffixSum[tailStart] + (count-1)*sepLen
		}
		return total
	}

	best := n
	for tailStart := n; tailStart >= 0; tailStart-- {
		if firstPerson >= 0 && tailStart == firstPerson+1 && firstPerson == 0 {
			// Keeping everything is already known not to fit.
			continue
		}
		if selectionLen(tailStart) <= totalBudget {
			best = tailStart
		} else if tailStart < n {
			break
		}
	}

	rendered := renderJournalSelection(entries, firstPerson, best, sep)
	if utf8.RuneCountInString(rendered) > totalBudget {
		return cutRunes(rendered, totalBudget)
	}
	return rendered
}

func renderJournalSelection(entries []string, firstPerson, tailStart int, sep string) string {
	n := len(entries)
	var parts []string
	if firstPerson < 0 || tailStart <= firstPerson {
		if tailStart > 0 {
			parts = append(parts, omittedLine(tailStart))
		}
		parts = append(parts, entries[tailStart:]...)
		return strings.Join(parts, sep)
	}
	if firstPerson > 0 {
		parts = append(parts, omittedLine(firstPerson))
	}
	parts = append(parts, entries[firstPerson])
	if gap := tailStart - firstPerson - 1; gap > 0 {
		parts = append(parts, omittedLine(gap))
	}
	if tailStart < n {
		parts = append(parts, entries[tailStart:]...)
	}
	return strings.Join(parts, sep)
}

func formatJournalEntry(m JournalMessage, msgLimit int) string {
	body := cutMessage(m.Text, msgLimit)
	if body == "" {
		return ""
	}
	author := strings.TrimSpace(m.Author)
	if author == "" {
		author = "unknown"
	}
	if at := strings.TrimSpace(m.At); at != "" {
		return fmt.Sprintf("[%s] %s: %s", at, author, body)
	}
	return fmt.Sprintf("%s: %s", author, body)
}

func cutMessage(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	head := strings.TrimRight(string(runes[:limit]), " \t\r\n")
	return head + JournalCutMark
}

func cutRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	mark := []rune(JournalCutMark)
	if limit <= len(mark) {
		return string(runes[:limit])
	}
	return strings.TrimRight(string(runes[:limit-len(mark)]), " \t\r\n") + JournalCutMark
}

func omittedLine(n int) string {
	if n == 1 {
		return "[1 message omitted]"
	}
	return fmt.Sprintf("[%d messages omitted]", n)
}
