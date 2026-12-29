package action

import (
	"encoding/json"
	"testing"

	"aacpanel/internal/checklist"
)

func TestSessionChecklistValidation(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"valid mark", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpMark, Text: "step", Was: checklist.Pending, Status: checklist.Active}}, true},
		{"valid add", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpAdd, Text: "new step"}}, true},
		{"valid keep", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, From: []checklist.Item{{Text: "a", Status: checklist.Pending}}, Items: []checklist.Item{{Text: "a", Status: checklist.Done}}}}, true},
		{"valid clear", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, From: []checklist.Item{{Text: "a", Status: checklist.Done}}, Items: []checklist.Item{}}}, true},
		{"missing edit", Request{ID: "1", Kind: SessionChecklist, Target: "demo"}, false},
		{"edit on other kind", Request{ID: "1", Kind: SessionSend, Target: "demo", Text: "hi",
			ChecklistEdit: &checklist.Change{Op: checklist.OpAdd, Text: "x"}}, false},
		{"bad op", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: "drop"}}, false},
		{"mark bad status", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpMark, Text: "step", Was: "bad", Status: checklist.Done}}, false},
		{"mark extra items", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpMark, Text: "step", Was: checklist.Pending, Status: checklist.Done, Items: []checklist.Item{{Text: "a", Status: checklist.Done}}}}, false},
		{"add nul", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpAdd, Text: "bad\x00step"}}, false},
		{"keep missing from", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, Items: []checklist.Item{}}}, false},
		{"keep missing items", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, From: []checklist.Item{}}}, false},
		{"keep with was", Request{ID: "1", Kind: SessionChecklist, Target: "demo",
			ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, Was: checklist.Pending, From: []checklist.Item{}, Items: []checklist.Item{}}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.Validate()
			if tc.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("expected error, got nil")
			}
		})
	}

	orig := Request{ID: "1", Kind: SessionChecklist, Target: "demo",
		ChecklistEdit: &checklist.Change{Op: checklist.OpKeep, From: []checklist.Item{}, Items: []checklist.Item{}}}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Request
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("round-tripped empty keep rejected: %v", err)
	}
}
