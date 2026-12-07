package taskreg

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTrimJournalCutBudgetFirstMessageAndOmittedCount(t *testing.T) {
	t.Run("message cut at 1200 runes with mark", func(t *testing.T) {
		longBody := strings.Repeat("é", JournalMessageMaxRunes+250)
		exactBody := strings.Repeat("a", JournalMessageMaxRunes)
		got := TrimJournal([]JournalMessage{
			{At: "2026-12-07T10:00:00Z", Author: "person", Text: exactBody, FromPerson: true},
			{At: "2026-12-07T10:01:00Z", Author: "assistant", Text: longBody},
		})
		parts := strings.Split(got, "\n\n")
		if len(parts) != 2 {
			t.Fatalf("expected 2 entries, got %d", len(parts))
		}
		if strings.Contains(parts[0], JournalCutMark) {
			t.Errorf("exact %d-rune message was cut unexpectedly", JournalMessageMaxRunes)
		}
		if !strings.HasSuffix(parts[1], JournalCutMark) {
			t.Errorf("overlong message missing cut mark %q: %q", JournalCutMark, parts[1][len(parts[1])-30:])
		}
		prefix := "[2026-12-07T10:01:00Z] assistant: "
		trimmedBody := strings.TrimSuffix(strings.TrimPrefix(parts[1], prefix), JournalCutMark)
		if gotRunes := utf8.RuneCountInString(trimmedBody); gotRunes != JournalMessageMaxRunes {
			t.Errorf("kept %d runes before cut mark, want %d", gotRunes, JournalMessageMaxRunes)
		}
	})

	t.Run("budget keeps first person message and newest messages with omitted count", func(t *testing.T) {
		const totalMsgs = 60
		msgs := make([]JournalMessage, 0, totalMsgs)
		msgs = append(msgs, JournalMessage{
			At:         "2026-12-07T09:00:00Z",
			Author:     "person",
			Text:       "INITIAL TASK: build transfer handoff",
			FromPerson: true,
		})
		for i := 1; i < totalMsgs; i++ {
			author := "assistant"
			if i%2 == 0 {
				author = "person"
			}
			msgs = append(msgs, JournalMessage{
				At:         fmt.Sprintf("2026-12-07T09:%02d:00Z", i),
				Author:     author,
				Text:       fmt.Sprintf("MSG-%02d ", i) + strings.Repeat("x", 1100),
				FromPerson: author == "person",
			})
		}

		got := TrimJournal(msgs)
		if n := utf8.RuneCountInString(got); n > JournalMaxRunes {
			t.Fatalf("journal length = %d runes, exceeds budget %d", n, JournalMaxRunes)
		}
		if !strings.Contains(got, "INITIAL TASK: build transfer handoff") {
			t.Fatal("first person message (the task) was dropped")
		}
		if !strings.Contains(got, "MSG-59 ") {
			t.Fatal("newest message MSG-59 was dropped")
		}

		keptTail := 0
		for i := 1; i < totalMsgs; i++ {
			if strings.Contains(got, fmt.Sprintf("MSG-%02d ", i)) {
				keptTail++
			}
		}
		omitted := (totalMsgs - 1) - keptTail
		if omitted <= 0 {
			t.Fatalf("expected middle messages to be omitted for %d messages, keptTail=%d", totalMsgs, keptTail)
		}
		wantOmitted := fmt.Sprintf("[%d messages omitted]", omitted)
		if !strings.Contains(got, wantOmitted) {
			t.Fatalf("missing omitted count line %q in journal", wantOmitted)
		}
		iTask := strings.Index(got, "INITIAL TASK")
		iOmit := strings.Index(got, wantOmitted)
		iNewest := strings.Index(got, "MSG-59 ")
		if !(iTask < iOmit && iOmit < iNewest) {
			t.Fatalf("unexpected ordering: task=%d omit=%d newest=%d", iTask, iOmit, iNewest)
		}
		// Ensure every dropped message is strictly older than every kept tail message.
		firstKept := totalMsgs - keptTail
		if strings.Contains(got, fmt.Sprintf("MSG-%02d ", firstKept-1)) {
			t.Errorf("expected MSG-%02d to be omitted", firstKept-1)
		}
		if !strings.Contains(got, fmt.Sprintf("MSG-%02d ", firstKept)) {
			t.Errorf("expected MSG-%02d to be kept", firstKept)
		}
	})

	t.Run("single omitted message uses singular wording", func(t *testing.T) {
		msgs := []JournalMessage{
			{At: "t0", Author: "person", Text: "first task", FromPerson: true},
			{At: "t1", Author: "assistant", Text: strings.Repeat("b", 120)},
			{At: "t2", Author: "assistant", Text: "latest reply"},
		}
		got := trimJournalWith(msgs, 1200, 90)
		if !strings.Contains(got, "[1 message omitted]") || !strings.Contains(got, "first task") || !strings.Contains(got, "latest reply") {
			t.Fatalf("unexpected single-omitted journal:\n%s", got)
		}
	})
}

func TestHandoffReadRendersThreePartsInOrderAndKeepsLegacyUnchanged(t *testing.T) {
	writtenAt := time.Date(2026, 12, 7, 11, 30, 0, 0, time.UTC)
	stamp := &TransferStamp{
		Session:      "worker-1",
		Conversation: "11111111-2222-4333-8444-555555555555",
		Agent:        "claude",
		Contour:      "work",
		Account:      "day",
		Model:        "claude-opus-4-6",
		Role:         "backend executor",
		CWD:          "/srv/proj",
		Branch:       "feat/handoff",
		WrittenAt:    writtenAt,
		Reason:       "reset",
	}
	journal := "[2026-12-07T11:00:00Z] person: Ship the feature\n\n[2026-12-07T11:29:00Z] assistant: Ready for reset."

	full := Handoff{
		Key:         "h-new",
		Title:       "Saved progress",
		At:          &writtenAt,
		SessionName: "worker-1",
		Next:        "Run full check",
		Body:        json.RawMessage(`"Completed parts 1 and 2."`),
		Tasks:       json.RawMessage(`{"created":[7],"closed":[5],"touched":[7]}`),
		Stamp:       stamp,
		Journal:     journal,
	}
	rawFull, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}

	readText := registryToolReply(t, "handoff_read", `{"key":"h-new"}`, rawFull)
	idxTitle := strings.Index(readText, `"title":"Saved progress"`)
	idxMarkdown := strings.Index(readText, `"markdown":"Completed parts 1 and 2."`)
	idxTasks := strings.Index(readText, `"tasks":{`)
	idxStamp := strings.Index(readText, `"stamp":{`)
	idxJournal := strings.Index(readText, `"journal":"[2026-12-07T11:00:00Z] person: Ship the feature`)
	if idxTitle < 0 || idxMarkdown < 0 || idxTasks < 0 || idxStamp < 0 || idxJournal < 0 {
		t.Fatalf("handoff_read missing expected parts: %s", readText)
	}
	if !(idxTitle < idxMarkdown && idxMarkdown < idxTasks && idxTasks < idxStamp && idxStamp < idxJournal) {
		t.Fatalf("handoff_read parts out of order (title=%d markdown=%d tasks=%d stamp=%d journal=%d): %s",
			idxTitle, idxMarkdown, idxTasks, idxStamp, idxJournal, readText)
	}

	var decoded HandoffRead
	if err := json.Unmarshal([]byte(readText), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Stamp == nil || decoded.Stamp.Session != "worker-1" || decoded.Stamp.Agent != "claude" ||
		decoded.Stamp.Contour != "work" || decoded.Stamp.Account != "day" || decoded.Stamp.Model != "claude-opus-4-6" ||
		decoded.Stamp.Role != "backend executor" || decoded.Stamp.CWD != "/srv/proj" || decoded.Stamp.Branch != "feat/handoff" ||
		decoded.Stamp.Reason != "reset" || !decoded.Stamp.WrittenAt.Equal(writtenAt) {
		t.Fatalf("decoded stamp = %+v", decoded.Stamp)
	}
	if decoded.Journal != journal {
		t.Fatalf("decoded journal = %q, want %q", decoded.Journal, journal)
	}

	// handoff_write keeps the confirmation small without echoing the captured stamp or journal.
	writeText := registryToolReply(t, "handoff_write", `{"title":"Saved progress","markdown":"Completed parts 1 and 2."}`, rawFull)
	if strings.Contains(writeText, `"stamp"`) || strings.Contains(writeText, `"journal"`) {
		t.Fatalf("handoff_write reply echoed stamp or journal: %s", writeText)
	}

	// Legacy handoffs without stamp or journal read identically to before.
	legacy := Handoff{
		Key:         "h-old",
		Title:       "Legacy",
		At:          &writtenAt,
		SessionName: "worker-1",
		Next:        "Continue",
		Body:        json.RawMessage(`"Old markdown"`),
		Tasks:       json.RawMessage(`{"created":[],"closed":[],"touched":[]}`),
	}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	legacyText := registryToolReply(t, "handoff_read", `{"key":"h-old"}`, rawLegacy)
	if strings.Contains(legacyText, `"stamp"`) || strings.Contains(legacyText, `"journal"`) {
		t.Fatalf("legacy handoff_read emitted stamp or journal: %s", legacyText)
	}
}
