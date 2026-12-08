package store

import (
	"strings"
	"testing"
	"time"

	"aacpanel/internal/taskreg"
)

func TestWriteAndReadHandoffWithStampAndJournalPG(t *testing.T) {
	s, root := profileStore(t)
	p := panelTaskProject(t, s, root, "handoff-ctx")
	actor := taskreg.Actor{Conversation: "11111111-2222-4333-8444-555555555555", Name: "worker"}

	stamp := &taskreg.TransferStamp{
		Session:      "worker",
		Conversation: actor.Conversation,
		Agent:        "codex",
		Contour:      "work",
		Account:      "night",
		Model:        "gpt-5.4",
		Role:         "reviewer",
		CWD:          p.Path,
		Branch:       "feat/test",
		Reason:       "reset",
	}
	journal := "[2026-12-07T10:00:00Z] person: Review the diff\n\n[2026-12-07T10:02:00Z] assistant: Looks clean."

	// Create a task touched by actor so the handoff links to it, letting us verify
	// Store.Task (apiTask) and Store.HandoffSummary (SessionStart) omit stamp & journal.
	taskTitle := "Check single storage"
	createdTask, err := s.WriteTask(t.Context(), p.ID, 0, actor, taskreg.Edit{Title: &taskTitle})
	if err != nil {
		t.Fatal(err)
	}

	written, err := s.WriteHandoffWithContext(t.Context(), p.ID, actor, p.Path, taskreg.HandoffInput{
		Title:    "Review saved",
		Markdown: "Finished checking edge cases.",
		Next:     "Merge the branch",
	}, stamp, journal)
	if err != nil {
		t.Fatal(err)
	}

	// Verify stamp and journal are stored ONLY in their dedicated columns, never copied into source/source_json.
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var rawSource, rawSourceJSON string
	if err := pool.QueryRow(t.Context(), `SELECT source, source_json::text FROM project_handoffs WHERE project_id=$1 AND key=$2`, p.ID, written.Key).Scan(&rawSource, &rawSourceJSON); err != nil {
		t.Fatal(err)
	}
	for label, blob := range map[string]string{"source": rawSource, "source_json": rawSourceJSON} {
		if strings.Contains(blob, "Review the diff") || strings.Contains(blob, `"journal"`) || strings.Contains(blob, `"stamp"`) {
			t.Errorf("%s copied stamp or journal into JSON blob: %s", label, blob)
		}
	}

	// Store.Task (used by apiTask) and Store.HandoffSummary (used by SessionStart hook) must carry neither stamp nor journal.
	detail, err := s.Task(t.Context(), p.ID, createdTask.Number)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Handoffs) != 1 {
		t.Fatalf("task handoffs = %d, want 1", len(detail.Handoffs))
	}
	if detail.Handoffs[0].Stamp != nil || detail.Handoffs[0].Journal != "" || strings.Contains(string(detail.Handoffs[0].Source), "Review the diff") {
		t.Errorf("Task() leaked stamp or journal to phone payload: stamp=%+v journal=%q source=%s",
			detail.Handoffs[0].Stamp, detail.Handoffs[0].Journal, detail.Handoffs[0].Source)
	}
	summary, err := s.HandoffSummary(t.Context(), p.ID, written.Key)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Stamp != nil || summary.Journal != "" || strings.Contains(string(summary.Source), "Review the diff") {
		t.Errorf("HandoffSummary() leaked stamp or journal: stamp=%+v journal=%q source=%s",
			summary.Stamp, summary.Journal, summary.Source)
	}

	// Only Handoff() (used by handoff_read) returns stamp and journal.
	got, err := s.Handoff(t.Context(), p.ID, written.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stamp == nil {
		t.Fatal("stored handoff lost its transfer stamp")
	}
	if got.Stamp.Session != "worker" || got.Stamp.Conversation != actor.Conversation ||
		got.Stamp.Agent != "codex" || got.Stamp.Contour != "work" || got.Stamp.Account != "night" ||
		got.Stamp.Model != "gpt-5.4" || got.Stamp.Role != "reviewer" ||
		got.Stamp.CWD != p.Path || got.Stamp.Branch != "feat/test" || got.Stamp.Reason != "reset" {
		t.Fatalf("read stamp = %+v", got.Stamp)
	}
	if got.At == nil || !got.Stamp.WrittenAt.Equal(*got.At) {
		t.Fatalf("stamp writtenAt = %v, want handoff at %v", got.Stamp.WrittenAt, got.At)
	}
	if got.Journal != journal {
		t.Fatalf("read journal = %q, want %q", got.Journal, journal)
	}

	// Plain WriteHandoff leaves stamp nil and journal empty.
	plain, err := s.WriteHandoff(t.Context(), p.ID, actor, p.Path, taskreg.HandoffInput{
		Title:    "Plain",
		Markdown: "Legacy path",
	})
	if err != nil {
		t.Fatal(err)
	}
	gotPlain, err := s.Handoff(t.Context(), p.ID, plain.Key)
	if err != nil {
		t.Fatal(err)
	}
	if gotPlain.Stamp != nil || gotPlain.Journal != "" {
		t.Fatalf("plain handoff unexpectedly got stamp=%+v journal=%q", gotPlain.Stamp, gotPlain.Journal)
	}
}

func TestPendingSaveReasonPG(t *testing.T) {
	s, _ := profileStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	const conv = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	got, err := s.PendingSaveReason(t.Context(), conv)
	if err != nil || got != taskreg.ReasonOwn {
		t.Fatalf("no active cycle: got %q, %v; want %q", got, err, taskreg.ReasonOwn)
	}

	for i, finish := range []string{PrepareRestart, PrepareReset, PrepareClose, PrepareFinalize, "convert"} {
		id := conv[:len(conv)-1] + string(rune('1'+i))
		if err := s.KeepRestartCycle(t.Context(), RestartCycle{
			Conversation: id, Session: "worker", CommandAt: now, Manual: true, Finish: finish, Done: false,
		}); err != nil {
			t.Fatal(err)
		}
		got, err = s.PendingSaveReason(t.Context(), id)
		if err != nil || got != finish {
			t.Fatalf("active %s cycle: got %q, %v; want %q", finish, got, err, finish)
		}
	}

	// Active convert cycles include their target agent from session_converts.
	for i, target := range []string{"codex", "claude", "agy"} {
		id := conv[:len(conv)-1] + string(rune('a'+i))
		if err := s.BeginConvert(t.Context(), id, "worker", target, false, now); err != nil {
			t.Fatal(err)
		}
		want := "convert to " + target
		got, err = s.PendingSaveReason(t.Context(), id)
		if err != nil || got != want {
			t.Fatalf("active convert to %s: got %q, %v; want %q", target, got, err, want)
		}
	}

	// A finished convert cycle no longer counts as a pending save request even
	// if its session_converts row has not been pruned yet.
	doneConv := conv[:len(conv)-1] + "f"
	if err := s.BeginConvert(t.Context(), doneConv, "worker", "codex", false, now); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepRestartCycle(t.Context(), RestartCycle{
		Conversation: doneConv, Session: "worker", CommandAt: now, Manual: true, Finish: PrepareConvert, Done: true,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.PendingSaveReason(t.Context(), doneConv)
	if err != nil || got != taskreg.ReasonOwn {
		t.Fatalf("done convert cycle: got %q, %v; want %q", got, err, taskreg.ReasonOwn)
	}

	// A finished cycle no longer counts as a pending save request.
	if err := s.KeepRestartCycle(t.Context(), RestartCycle{
		Conversation: conv, Session: "worker", CommandAt: now, Manual: true, Finish: PrepareReset, Done: true,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.PendingSaveReason(t.Context(), conv)
	if err != nil || got != taskreg.ReasonOwn {
		t.Fatalf("done cycle: got %q, %v; want %q", got, err, taskreg.ReasonOwn)
	}

	for in, want := range map[string]string{
		"":                 taskreg.ReasonOwn,
		"restart":          "restart",
		"reset":            "reset",
		"convert to codex": "convert to codex",
		"convert:agy":      "convert to agy",
		"convert_claude":   "convert to claude",
	} {
		if got := SaveReason(in); got != want {
			t.Errorf("SaveReason(%q) = %q, want %q", in, got, want)
		}
	}
}
