package checklist

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestEditPreservesAtPicksSingleActiveAndChecksStaleState(t *testing.T) {
	dir := t.TempDir()
	b := named("lab", sid, 123)
	t1 := t0.Add(5 * time.Minute)
	t2 := t0.Add(10 * time.Minute)

	// Editing before any checklist exists creates one with pid 0 and at = now.
	created, err := Edit(dir, b, Change{Op: OpAdd, Text: "initial"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if created.PID != 0 || created.At != t0.Format(Stamp) || created.Edited != t0.Format(Stamp) || created.SessionID != sid {
		t.Fatalf("created = %+v", created)
	}

	// Agent write clears edited first (refused), then writes its list.
	if _, err := Keep(dir, b, []Item{{Text: "a", Status: Active}}, "note", t0); !errors.As(err, new(EditedError)) {
		t.Fatalf("expected EditedError, got %v", err)
	}
	agentList, err := Keep(dir, b, []Item{
		{Text: "first", Status: Active},
		{Text: "second", Status: Pending},
	}, "keep note", t0)
	if err != nil {
		t.Fatal(err)
	}

	// Marking second as active demotes first to pending and keeps At/PID/Note.
	marked, err := Edit(dir, b, Change{Op: OpMark, Text: "second", Was: Pending, Status: Active}, t1)
	if err != nil {
		t.Fatal(err)
	}
	if marked.At != agentList.At || marked.PID != 123 || marked.Note != "keep note" || marked.Edited != t1.Format(Stamp) {
		t.Fatalf("marked metadata = %+v", marked)
	}
	if marked.Items[0].Status != Pending || marked.Items[0].Since != "" ||
		marked.Items[1].Status != Active || marked.Items[1].Since != t1.Format(Stamp) {
		t.Fatalf("marked items = %+v", marked.Items)
	}

	// Stale was is refused without modifying the file.
	if _, err := Edit(dir, b, Change{Op: OpMark, Text: "second", Was: Pending, Status: Done}, t2); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale mark err = %v, want ErrChanged", err)
	}
	if after := Read(dir, lab, "lab"); after.Edited != t1.Format(Stamp) || after.Items[1].Status != Active {
		t.Fatalf("stale mark modified file: %+v", after)
	}

	// Stale keep base (different steps) is refused without modifying the file.
	if _, err := Edit(dir, b, Change{
		Op:    OpKeep,
		From:  []Item{{Text: "first", Status: Active}, {Text: "second", Status: Pending}},
		Items: []Item{{Text: "x", Status: Pending}},
	}, t2); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale keep err = %v, want ErrChanged", err)
	}

	// Agent merely reading the checklist clears Edited; saving with the same
	// From still succeeds without a false conflict.
	if _, edited, err := ReadAndClearEdited(dir, b); err != nil || !edited {
		t.Fatalf("ReadAndClearEdited = edited:%v err:%v", edited, err)
	}
	replaced, err := Edit(dir, b, Change{
		Op:    OpKeep,
		From:  []Item{{Text: "first", Status: Pending}, {Text: "second", Status: Active}},
		Items: []Item{{Text: "second", Status: Active}, {Text: "third", Status: Pending}},
	}, t2)
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Note != "keep note" || replaced.Items[0].Since != t1.Format(Stamp) || len(replaced.Items) != 2 {
		t.Fatalf("replaced = %+v", replaced)
	}
	cleared, err := Edit(dir, b, Change{
		Op:    OpKeep,
		From:  []Item{{Text: "second", Status: Active}, {Text: "third", Status: Pending}},
		Items: []Item{},
	}, t2)
	if err != nil {
		t.Fatal(err)
	}
	// Clearing leaves a tombstone with empty items, empty note, and Edited set.
	if cleared == nil || len(cleared.Items) != 0 || cleared.Note != "" || cleared.Edited == "" {
		t.Fatalf("empty keep = %+v, want empty tombstone with Edited", cleared)
	}
	if s := standing(cleared); s != "" {
		t.Fatalf("standing on cleared tombstone = %q, want empty", s)
	}
	if c, err := Copy(dir, cleared, named("copy", sid, 1)); err != nil || c != nil {
		t.Fatalf("Copy on cleared tombstone = %+v %v", c, err)
	}
	// Adding a step on top of the tombstone starts a fresh list with no stale note.
	restarted, err := Edit(dir, b, Change{Op: OpAdd, Text: "fresh"}, t2.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.Items) != 1 || restarted.Items[0].Text != "fresh" || restarted.Note != "" || restarted.Edited == "" {
		t.Fatalf("add after clear = %+v", restarted)
	}
}

func TestCopyCarriesEdited(t *testing.T) {
	dir := t.TempDir()
	src := &Checklist{
		ConfigDir: "/srv/claude",
		Dir:       "/srv/proj/lab",
		Name:      "lab",
		SessionID: sid,
		At:        t0.Format(Stamp),
		Edited:    t0.Add(time.Minute).Format(Stamp),
		Note:      "n",
		Items:     []Item{{Text: "step", Status: Active}},
	}
	dst := named("lab-copy", sid, 77)
	copied, err := Copy(dir, src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Edited != src.Edited {
		t.Fatalf("copied.Edited = %q, want %q", copied.Edited, src.Edited)
	}
	if got := Read(dir, lab, "lab-copy"); got == nil || got.Edited != src.Edited {
		t.Fatalf("read copied = %+v", got)
	}
}

func TestConcurrentEditAndKeepLoseNoChange(t *testing.T) {
	for round := range 25 {
		dir := t.TempDir()
		b := named("lab", sid, 11)
		if _, err := Keep(dir, b, []Item{{Text: "base", Status: Active}}, "", t0); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var editErrA, editErrB, keepErr error
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			_, editErrA = Edit(dir, b, Change{Op: OpAdd, Text: "human-a"}, t0.Add(time.Second))
		}()
		go func() {
			defer wg.Done()
			<-start
			_, editErrB = Edit(dir, b, Change{Op: OpAdd, Text: "human-b"}, t0.Add(time.Second))
		}()
		go func() {
			defer wg.Done()
			<-start
			_, keepErr = Keep(dir, b, []Item{{Text: "agent", Status: Active}}, "", t0.Add(2*time.Second))
		}()
		close(start)
		wg.Wait()
		if editErrA != nil || editErrB != nil {
			t.Fatalf("round %d: edits failed: a=%v b=%v", round, editErrA, editErrB)
		}
		final := Read(dir, lab, "lab")
		if final == nil {
			t.Fatalf("round %d: checklist vanished", round)
		}
		has := map[string]bool{}
		for _, it := range final.Items {
			has[it.Text] = true
		}
		if !has["human-a"] || !has["human-b"] {
			t.Fatalf("round %d: human edit lost: keepErr=%v items=%+v", round, keepErr, final.Items)
		}
		var editedErr EditedError
		if keepErr != nil && !errors.As(keepErr, &editedErr) {
			t.Fatalf("round %d: unexpected keepErr: %v", round, keepErr)
		}
		if keepErr == nil && !has["agent"] {
			t.Fatalf("round %d: keep succeeded but agent item was lost: %+v", round, final.Items)
		}
	}
}
