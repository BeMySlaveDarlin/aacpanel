package chat

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalFromClaudeCodexAndAgyFeeds(t *testing.T) {
	t.Run("claude feed", func(t *testing.T) {
		items := []Item{
			{Role: "shots", Pos: 10, At: "2026-12-07T10:00:00Z", Shots: []Shot{{Index: 0, Media: "image/png"}}},
			{Role: "me", Pos: 10, At: "2026-12-07T10:00:00Z", Text: "<system-reminder>hidden hook note</system-reminder>\n[Mon 07.12.2026 10:00 +0700]\nContext: 12%\nLoad: CPU 5%\n\nFix the handoff reader\n/tmp/files/20261207-100000-abcdef-spec.pdf",
				Files: []FileRef{{Path: "/tmp/files/20261207-100000-abcdef-spec.pdf", Name: "spec.pdf"}}},
			{Role: "mind", Pos: 11, At: "2026-12-07T10:00:01Z", Text: "private chain of thought"},
			{Role: "think", Pos: 11, At: "2026-12-07T10:00:01Z", Count: 1, Tokens: 400},
			{Role: "tools", Pos: 12, At: "2026-12-07T10:00:02Z", Calls: []ToolCall{{Name: "Read", Arg: "task.go"}}},
			{Role: "tool", Pos: 12, At: "2026-12-07T10:00:02Z", Name: "SessionStart hook", Kind: "hook", Arg: "injected"},
			{Role: "mail", Pos: 13, At: "2026-12-07T10:00:03Z", Source: "hook", From: "stop-hook", Text: "hook feedback should drop"},
			{Role: "mail", Pos: 14, At: "2026-12-07T10:00:04Z", Source: "panel", From: "context restart", Text: "save and call session_ready"},
			{Role: "mail", Pos: 15, At: "2026-12-07T10:00:05Z", Source: "agent", From: "researcher", Text: "subagent handback should drop"},
			{Role: "asked", Pos: 16, At: "2026-12-07T10:00:06Z", Asked: []Asked{{Header: "Storage", Text: "Where to store the journal?", Answer: []string{"project_handoffs"}, Note: "migration 092"}}},
			{Role: "mail", Pos: 17, At: "2026-12-07T10:00:07Z", Source: "session", From: "aacpanel", Text: "Use migration 092."},
			{Role: "mail", Pos: 18, At: "2026-12-07T10:00:08Z", Source: "session", Dir: "out", From: "aacpanel", Text: "Migration 092 is ready."},
			{Role: "me", Pos: 19, At: "2026-12-07T10:00:09Z", State: "withdrawn", Text: "never sent message"},
			{Role: "sent", Pos: 20, At: "2026-12-07T10:00:10Z", Files: []FileRef{{Path: "/srv/report.md", Name: "report.md"}}},
			{Role: "ai", Pos: 21, At: "2026-12-07T10:00:11Z", Text: "Implemented handoff stamp and journal."},
			{Role: "turn", Pos: 22, At: "2026-12-07T10:00:12Z", MS: 1200},
		}

		msgs := JournalMessages(items)
		if len(msgs) != 6 {
			t.Fatalf("claude kept %d messages, want 6: %+v", len(msgs), msgs)
		}
		if !msgs[0].FromPerson || msgs[0].Author != "person" ||
			!strings.Contains(msgs[0].Text, "[image: image/png]") ||
			!strings.Contains(msgs[0].Text, "[file: spec.pdf]") ||
			!strings.Contains(msgs[0].Text, "Fix the handoff reader") {
			t.Errorf("first message = %+v", msgs[0])
		}
		for _, forbidden := range []string{"hidden hook note", "Context: 12%", "/tmp/files/20261207", "private chain of thought", "hook feedback", "save and call session_ready", "subagent handback", "never sent message", "task.go"} {
			for _, m := range msgs {
				if strings.Contains(m.Text, forbidden) {
					t.Errorf("dropped content %q leaked into journal message %+v", forbidden, m)
				}
			}
		}
		if msgs[1].Author != "question" || !strings.Contains(msgs[1].Text, "Where to store the journal?") || !strings.Contains(msgs[1].Text, "project_handoffs") || !strings.Contains(msgs[1].Text, "migration 092") {
			t.Errorf("asked message = %+v", msgs[1])
		}
		if msgs[2].Author != "from aacpanel" || msgs[2].Text != "Use migration 092." {
			t.Errorf("incoming letter = %+v", msgs[2])
		}
		if msgs[3].Author != "to aacpanel" || msgs[3].Text != "Migration 092 is ready." {
			t.Errorf("outgoing letter = %+v", msgs[3])
		}
		if msgs[4].Author != "assistant" || msgs[4].Text != "[file: report.md]" {
			t.Errorf("sent file message = %+v", msgs[4])
		}
		if msgs[5].Author != "assistant" || msgs[5].Text != "Implemented handoff stamp and journal." {
			t.Errorf("ai message = %+v", msgs[5])
		}
	})

	t.Run("codex feed", func(t *testing.T) {
		items := []Item{
			{Role: "me", Pos: 1, At: "2026-12-07T11:00:00Z",
				Text:  "Check this diagram\n/srv/uploads/20261207-110000-a1b2c3-arch.png",
				Shots: []Shot{{Upload: "20261207-110000-a1b2c3-arch.png", Path: "/srv/uploads/20261207-110000-a1b2c3-arch.png", Media: "image/png"}}},
			{Role: "mind", Pos: 2, At: "2026-12-07T11:00:01Z", Text: "reasoning summary"},
			{Role: "tools", Pos: 3, At: "2026-12-07T11:00:02Z", Calls: []ToolCall{{Name: "Bash", Arg: "go test ./..."}}},
			{Role: "shell", Pos: 4, At: "2026-12-07T11:00:03Z", Text: "git status"},
			{Role: "shellout", Pos: 4, At: "2026-12-07T11:00:03Z", Command: "git status", Text: "clean"},
			{Role: "asked", Pos: 5, At: "2026-12-07T11:00:04Z", Asked: []Asked{{Text: "Proceed with refactor?", Answer: []string{"Yes"}}}},
			{Role: "plan", Pos: 6, At: "2026-12-07T11:00:05Z", Text: "1. Add column\n2. Wire reader"},
			{Role: "mail", Pos: 7, At: "2026-12-07T11:00:06Z", Source: "session", Dir: "out", From: "lead", Text: "Patch ready for review."},
			{Role: "ai", Pos: 8, At: "2026-12-07T11:00:07Z", Text: "All Codex checks passed."},
		}

		msgs := JournalMessages(items)
		if len(msgs) != 5 {
			t.Fatalf("codex kept %d messages, want 5: %+v", len(msgs), msgs)
		}
		if !strings.Contains(msgs[0].Text, "[image: arch.png]") || strings.Contains(msgs[0].Text, "/srv/uploads/") {
			t.Errorf("codex image placeholder = %q", msgs[0].Text)
		}
		if msgs[1].Author != "question" || !strings.Contains(msgs[1].Text, "Proceed with refactor?") || !strings.Contains(msgs[1].Text, "Yes") {
			t.Errorf("codex asked = %+v", msgs[1])
		}
		if msgs[2].Author != "assistant" || !strings.Contains(msgs[2].Text, "Add column") {
			t.Errorf("codex plan = %+v", msgs[2])
		}
		if msgs[3].Author != "to lead" || msgs[3].Text != "Patch ready for review." {
			t.Errorf("codex letter = %+v", msgs[3])
		}
		if msgs[4].Author != "assistant" || msgs[4].Text != "All Codex checks passed." {
			t.Errorf("codex ai = %+v", msgs[4])
		}
	})

	t.Run("agy feed", func(t *testing.T) {
		items := []Item{
			{Role: "shots", Pos: 100, At: "2026-12-07T12:00:00Z", Shots: []Shot{{Index: 0, Path: "/tmp/20261207-120000-112233-mockup.webp", Media: "image/webp"}}},
			{Role: "me", Pos: 100, At: "2026-12-07T12:00:00Z", Text: "Implement the Gemini path"},
			{Role: "mind", Pos: 101, At: "2026-12-07T12:00:01Z", Text: "agy internal thinking"},
			{Role: "tools", Pos: 102, At: "2026-12-07T12:00:02Z", Calls: []ToolCall{{Name: "Edit", Arg: "holder.go"}}},
			{Role: "permitted", Pos: 103, At: "2026-12-07T12:00:03Z", Rows: []Permitted{{Tool: "Bash", Decision: "allow"}}},
			{Role: "notice", Pos: 104, At: "2026-12-07T12:00:04Z", Text: "system notice"},
			{Role: "asked", Pos: 105, At: "2026-12-07T12:00:05Z", Asked: []Asked{{Header: "Mode", Text: "Keep auto mode?", Answer: []string{"Keep auto"}}}},
			{Role: "mail", Pos: 106, At: "2026-12-07T12:00:06Z", Source: "session", From: "aacpanel", Text: "Report commit SHA."},
			{Role: "ai", Pos: 107, At: "2026-12-07T12:00:07Z", Text: "Gemini reset implemented and tested."},
		}

		msgs := JournalMessages(items)
		if len(msgs) != 4 {
			t.Fatalf("agy kept %d messages, want 4: %+v", len(msgs), msgs)
		}
		if !msgs[0].FromPerson || !strings.Contains(msgs[0].Text, "[image: mockup.webp]") || !strings.Contains(msgs[0].Text, "Implement the Gemini path") {
			t.Errorf("agy first message = %+v", msgs[0])
		}
		if msgs[1].Author != "question" || !strings.Contains(msgs[1].Text, "Keep auto") {
			t.Errorf("agy asked = %+v", msgs[1])
		}
		if msgs[2].Author != "from aacpanel" || msgs[2].Text != "Report commit SHA." {
			t.Errorf("agy mail = %+v", msgs[2])
		}
		if msgs[3].Author != "assistant" || msgs[3].Text != "Gemini reset implemented and tested." {
			t.Errorf("agy ai = %+v", msgs[3])
		}
	})
}

func TestClientJournalPaginatesAndHandlesUnavailableFeed(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "chat.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	first10 := int64(10)
	first1 := int64(1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req Req
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				var reply Reply
				switch {
				case req.Session == "hang":
					time.Sleep(2 * time.Second)
					return
				case req.Session == "broken":
					reply = Reply{OK: false, Error: "transcript not found"}
				case req.Before == nil:
					reply = Reply{
						OK: true, MoreBefore: true, First: &first10,
						Items: []Item{
							{Role: "ai", Pos: 10, At: "2026-12-07T10:05:00Z", Text: "Second reply"},
						},
					}
				default:
					reply = Reply{
						OK: true, MoreBefore: false, First: &first1,
						Items: []Item{
							{Role: "me", Pos: 1, At: "2026-12-07T10:00:00Z", Text: "First task"},
						},
					}
				}
				_ = json.NewEncoder(c).Encode(reply)
			}(conn)
		}
	}()

	client := New(sock)
	journal, err := client.Journal(t.Context(), "paginated")
	if err != nil {
		t.Fatalf("paginated journal: %v", err)
	}
	iFirst := strings.Index(journal, "First task")
	iSecond := strings.Index(journal, "Second reply")
	if iFirst < 0 || iSecond < 0 || iFirst >= iSecond {
		t.Fatalf("paginated journal out of order:\n%s", journal)
	}

	if _, err := client.Journal(t.Context(), "broken"); err == nil || !strings.Contains(err.Error(), "transcript not found") {
		t.Fatalf("broken feed err = %v, want transcript not found", err)
	}

	shortCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.Journal(shortCtx, "hang"); err == nil {
		t.Fatal("hanging feed succeeded unexpectedly")
	}

	var nilClient *Client
	if _, err := nilClient.Journal(t.Context(), "any"); err == nil {
		t.Fatal("nil client succeeded unexpectedly")
	}
}
