package executor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	"aacpanel/internal/mcp"
)

func TestSessionChecklistEditsAcrossSessions(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	onTheStream(t, false)
	e, _ := newTest(t, "")
	place := sessionPlace(t, "demo")
	b := mcp.Binding{Place: place, Name: "demo", SessionID: "s-1", PID: 10}
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if _, err := checklist.Keep(checklist.Dir(), b, []checklist.Item{
		{Text: "secret step wording", Status: checklist.Pending},
	}, "", t0); err != nil {
		t.Fatal(err)
	}

	r := req(action.SessionChecklist, "demo")
	r.ChecklistEdit = &checklist.Change{Op: checklist.OpMark, Text: "secret step wording", Was: checklist.Pending, Status: checklist.Active}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail, "secret step wording") {
		t.Fatalf("detail leaked step text: %q", detail)
	}
	if got := checklist.Read(checklist.Dir(), place, "demo"); got == nil || got.Items[0].Status != checklist.Active || got.Edited == "" {
		t.Fatalf("after mark: %+v", got)
	}

	// Stale mark returns ErrChanged.
	if _, err := e.Execute(context.Background(), r); !errors.Is(err, checklist.ErrChanged) {
		t.Fatalf("stale mark err = %v, want ErrChanged", err)
	}

	// Codex thread binding via editChecklist.
	const tid = "019a1f00-0000-7000-8000-00000000abcd"
	tb := mcp.Binding{Place: mcp.Place{ConfigDir: "/srv/codex", Dir: "/srv/lab"}, Name: "codex-0000abcd", SessionID: tid, Codex: true}
	detail, err = editChecklist(tb, tb.Name, &checklist.Change{Op: checklist.OpAdd, Text: "thread secret"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail, "thread secret") {
		t.Fatalf("codex detail leaked step text: %q", detail)
	}
	if got := checklist.ReadThread(checklist.Dir(), tid); got == nil || len(got.Items) != 1 || got.Items[0].Text != "thread secret" {
		t.Fatalf("codex thread checklist = %+v", got)
	}
}
