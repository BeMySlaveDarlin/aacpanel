package store

import (
	"errors"
	"strings"
	"testing"

	"aacpanel/internal/contourrules"
)

func boolp(v bool) *bool { return &v }

func TestContourRulesCRUDAndOrderPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := WithActor(t.Context(), "phone")

	p := mustProfile(t, s, "work", root, 0)
	other := mustProfile(t, s, "personal", root, 1)

	tree, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tree[0].Rules == nil || len(tree[0].Rules) != 0 {
		t.Fatalf("profile without rules got %#v, expected non-nil empty slice", tree[0].Rules)
	}

	r1, err := s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp("First rule")})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Author != "phone" || !r1.Enabled || r1.Sort != 0 || r1.CreatedAt <= 0 {
		t.Fatalf("unexpected created rule: %+v", r1)
	}

	r2, err := s.CreateContourRule(WithActor(ctx, "work-lead"), p.ID, ContourRuleEdit{
		Text: strp("Second rule"), Enabled: boolp(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Enabled || r2.Author != "work-lead" || r2.Sort != 1 {
		t.Fatalf("unexpected second rule: %+v", r2)
	}

	// Insert at position 2 pushes r2 to position 3.
	r3, err := s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp("Middle rule"), Position: intp(2)})
	if err != nil {
		t.Fatal(err)
	}

	all, err := s.ContourRules(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != r1.ID || all[1].ID != r3.ID || all[2].ID != r2.ID {
		t.Fatalf("unexpected rule order after insert: %+v", all)
	}

	active, err := s.ActiveContourRules(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].ID != r1.ID || active[1].ID != r3.ID {
		t.Fatalf("ActiveContourRules = %+v, wanted r1 and r3", active)
	}

	// Move disabled rule to first place and enable it.
	moved, err := s.MoveContourRule(ctx, r2.ID, 1, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 3 || moved[0].ID != r2.ID || moved[1].ID != r1.ID || moved[2].ID != r3.ID {
		t.Fatalf("MoveContourRule gave %+v", moved)
	}

	updated, err := s.UpdateContourRule(WithActor(ctx, "reviewer"), r2.ID, ContourRuleEdit{
		Text: strp("Updated top rule"), Enabled: boolp(true),
	}, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Text != "Updated top rule" || !updated.Enabled || updated.Author != "reviewer" {
		t.Fatalf("UpdateContourRule gave %+v", updated)
	}

	// Reorder back cleanly.
	if err := s.ReorderContourRules(ctx, p.ID, []int{r1.ID, r2.ID, r3.ID}); err != nil {
		t.Fatal(err)
	}
	tree, err = s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotRules := tree[0].Rules
	if len(gotRules) != 3 || gotRules[0].ID != r1.ID || gotRules[1].ID != r2.ID || gotRules[2].ID != r3.ID {
		t.Fatalf("Profiles()[0].Rules = %+v", gotRules)
	}

	// Delete middle rule and verify sort compacts.
	if _, err := s.DeleteContourRule(ctx, r2.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	afterDel, err := s.ContourRules(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterDel) != 2 || afterDel[0].ID != r1.ID || afterDel[0].Sort != 0 || afterDel[1].ID != r3.ID || afterDel[1].Sort != 1 {
		t.Fatalf("after DeleteContourRule: %+v", afterDel)
	}

	// Cross-contour isolation.
	for name, opErr := range map[string]error{
		"update": func() error {
			_, e := s.UpdateContourRule(ctx, r1.ID, ContourRuleEdit{Text: strp("x")}, other.ID)
			return e
		}(),
		"delete": func() error { _, e := s.DeleteContourRule(ctx, r1.ID, other.ID); return e }(),
		"move":   func() error { _, e := s.MoveContourRule(ctx, r1.ID, 1, other.ID); return e }(),
	} {
		if !errors.Is(opErr, ErrForbidden) {
			t.Errorf("cross-contour %s gave %v, want ErrForbidden", name, opErr)
		}
	}

	// Journal recorded contour_rule operations with actor.
	entries, err := s.Journal(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var seenCreate, seenUpdate, seenDelete bool
	for _, e := range entries {
		if e.Entity != journalContourRule {
			continue
		}
		switch e.Op {
		case OpCreate:
			seenCreate = seenCreate || e.Actor == "phone"
		case OpUpdate:
			seenUpdate = true
		case OpDelete:
			seenDelete = true
		}
	}
	if !seenCreate || !seenUpdate || !seenDelete {
		t.Errorf("journal missing contour_rule entries: create=%v update=%v delete=%v", seenCreate, seenUpdate, seenDelete)
	}
}

func TestContourRulesLimitsAndValidationPG(t *testing.T) {
	s, root := profileStore(t)
	ctx := WithActor(t.Context(), "tester")

	p := mustProfile(t, s, "work", root, 0)

	for _, badText := range []string{"", "   \n ", "bad\x00rule", strings.Repeat("a", contourrules.MaxText+1)} {
		_, err := s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp(badText)})
		var bad ErrBadRequest
		if !errors.As(err, &bad) {
			t.Errorf("invalid text len=%d gave %v, want ErrBadRequest", len(badText), err)
		}
	}

	// Fill up to MaxPerContour and hit total enabled character cap (8000):
	// 16 enabled * 500 = 8000 exact; 17th enabled must be rejected, while
	// disabled rules are allowed up to MaxPerContour.
	maxLine := strings.Repeat("r", contourrules.MaxText)
	var firstDisabledID int
	for i := 0; i < contourrules.MaxPerContour; i++ {
		enabled := i < 16
		r, err := s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp(maxLine), Enabled: boolp(enabled)})
		if err != nil {
			t.Fatalf("create rule %d failed: %v", i, err)
		}
		if !enabled && firstDisabledID == 0 {
			firstDisabledID = r.ID
		}
	}

	// Enabling a disabled rule pushes enabled chars past MaxEnabledChars.
	_, err := s.UpdateContourRule(ctx, firstDisabledID, ContourRuleEdit{Enabled: boolp(true)}, p.ID)
	var bad ErrBadRequest
	if !errors.As(err, &bad) {
		t.Fatalf("enabling past MaxEnabledChars gave %v, want ErrBadRequest", err)
	}

	// Creating past MaxPerContour fails even when disabled.
	_, err = s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp("51st rule"), Enabled: boolp(false)})
	if !errors.As(err, &bad) {
		t.Fatalf("creating past MaxPerContour gave %v, want ErrBadRequest", err)
	}

	// Delete two active rules so enabled chars drop, then check adding another enabled past 8000 still rejects cleanly.
	all, err := s.ContourRules(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteContourRule(ctx, all[0].ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContourRule(ctx, p.ID, ContourRuleEdit{Text: strp(maxLine), Enabled: boolp(true)}); err != nil {
		t.Fatalf("expected room for one more 500-char enabled rule: %v", err)
	}

	// Unknown profile returns ErrNotFound.
	if _, err := s.ContourRules(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown profile ContourRules gave %v, want ErrNotFound", err)
	}
	if _, err := s.CreateContourRule(ctx, 999999, ContourRuleEdit{Text: strp("x")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown profile CreateContourRule gave %v, want ErrNotFound", err)
	}
}
