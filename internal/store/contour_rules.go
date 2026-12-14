package store

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"aacpanel/internal/contourrules"
)

// ContourRuleEdit holds the editable fields of a contour rule.
type ContourRuleEdit struct {
	Text     *string `json:"text"`
	Enabled  *bool   `json:"enabled"`
	Position *int    `json:"position"`
}

const contourRuleCols = `id, profile_id, sort, body, enabled, author, created_at, updated_at`

func scanContourRule(r pgx.CollectableRow) (contourrules.Rule, error) {
	var rule contourrules.Rule
	var created, updated time.Time
	if err := r.Scan(&rule.ID, &rule.ProfileID, &rule.Sort, &rule.Text, &rule.Enabled, &rule.Author, &created, &updated); err != nil {
		return rule, err
	}
	rule.CreatedAt = created.Unix()
	rule.UpdatedAt = updated.Unix()
	return rule, nil
}

func fillContourRules(ctx context.Context, pool *pgxpool.Pool, profiles []Profile) error {
	if len(profiles) == 0 {
		return nil
	}
	at := make(map[int]int, len(profiles))
	for i := range profiles {
		at[profiles[i].ID] = i
	}
	rows, err := pool.Query(ctx, `
		SELECT `+contourRuleCols+`
		FROM contour_rules ORDER BY profile_id, sort, id`)
	if err != nil {
		return err
	}
	rules, err := pgx.CollectRows(rows, scanContourRule)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if i, ok := at[rule.ProfileID]; ok {
			profiles[i].Rules = append(profiles[i].Rules, rule)
		}
	}
	return nil
}

// ContourRules returns all rules stored on profileID in display order.
func (s *Store) ContourRules(ctx context.Context, profileID int) (out []contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var exists int
	if err := pool.QueryRow(ctx, `SELECT 1 FROM profiles WHERE id = $1`, profileID).Scan(&exists); err != nil {
		return nil, missing(err, "there is no profile %d", profileID)
	}
	rows, err := pool.Query(ctx, `
		SELECT `+contourRuleCols+`
		FROM contour_rules WHERE profile_id = $1 ORDER BY sort, id`, profileID)
	if err != nil {
		return nil, err
	}
	out, err = pgx.CollectRows(rows, scanContourRule)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []contourrules.Rule{}
	}
	return out, nil
}

// ActiveContourRules returns enabled rules of profileID in delivery order.
func (s *Store) ActiveContourRules(ctx context.Context, profileID int) (out []contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT `+contourRuleCols+`
		FROM contour_rules WHERE profile_id = $1 AND enabled = true ORDER BY sort, id`, profileID)
	if err != nil {
		return nil, err
	}
	out, err = pgx.CollectRows(rows, scanContourRule)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []contourrules.Rule{}
	}
	return out, nil
}

// CreateContourRule adds a rule to profileID and records the change in the map journal.
func (s *Store) CreateContourRule(ctx context.Context, profileID int, e ContourRuleEdit) (out contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	if e.Text == nil {
		return out, badRequest("the rule text is not set")
	}
	text, err := contourrules.CleanText(*e.Text)
	if err != nil {
		return out, badRequest("%v", err)
	}
	enabled := true
	if e.Enabled != nil {
		enabled = *e.Enabled
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	var contourName string
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR UPDATE`, profileID).Scan(&contourName); err != nil {
		return out, missing(err, "there is no profile %d", profileID)
	}
	existing, err := lockContourRules(ctx, tx, profileID)
	if err != nil {
		return out, err
	}
	if len(existing) >= contourrules.MaxPerContour {
		return out, badRequest("contour %q already holds %d rules (limit %d)", contourName, len(existing), contourrules.MaxPerContour)
	}
	if enabled {
		if total := enabledRuneCount(existing) + utf8.RuneCountInString(text); total > contourrules.MaxEnabledChars {
			return out, badRequest("active rules on contour %q would total %d characters (limit %d)",
				contourName, total, contourrules.MaxEnabledChars)
		}
	}

	insertAt := len(existing)
	if e.Position != nil {
		if *e.Position < 1 || *e.Position > len(existing)+1 {
			return out, badRequest("position must be between 1 and %d", len(existing)+1)
		}
		insertAt = *e.Position - 1
	}

	for i, cur := range existing {
		wantSort := i
		if i >= insertAt {
			wantSort = i + 1
		}
		if cur.Sort != wantSort {
			if _, err := tx.Exec(ctx, `UPDATE contour_rules SET sort = $2 WHERE id = $1`, cur.ID, wantSort); err != nil {
				return out, err
			}
		}
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO contour_rules (profile_id, sort, body, enabled, author)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+contourRuleCols, profileID, insertAt, text, enabled, actorOf(ctx))
	out, err = scanContourRule(rowOnly{row})
	if err != nil {
		return out, err
	}
	if _, err := journal(ctx, tx, journalRow{
		entity:  journalContourRule,
		id:      out.ID,
		name:    contourName,
		op:      OpCreate,
		changes: changesOf(nil, normalized(contourRuleFields(out))),
	}); err != nil {
		return contourrules.Rule{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return contourrules.Rule{}, err
	}
	return out, nil
}

// UpdateContourRule edits text and/or enabled state of rule id. When
// expectProfile > 0, modifying a rule of another contour returns ErrForbidden.
func (s *Store) UpdateContourRule(ctx context.Context, id int, e ContourRuleEdit, expectProfile int) (out contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	var newText *string
	if e.Text != nil {
		v, err := contourrules.CleanText(*e.Text)
		if err != nil {
			return out, badRequest("%v", err)
		}
		newText = &v
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	before, err := scanContourRule(rowOnly{tx.QueryRow(ctx, `
		SELECT `+contourRuleCols+` FROM contour_rules WHERE id = $1 FOR UPDATE`, id)})
	if err != nil {
		return out, missing(err, "there is no contour rule %d", id)
	}
	if expectProfile > 0 && before.ProfileID != expectProfile {
		return out, fmt.Errorf("%w: rule %d belongs to another contour", ErrForbidden, id)
	}

	var contourName string
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR UPDATE`, before.ProfileID).Scan(&contourName); err != nil {
		return out, missing(err, "there is no profile %d", before.ProfileID)
	}
	existing, err := lockContourRules(ctx, tx, before.ProfileID)
	if err != nil {
		return out, err
	}

	text := before.Text
	if newText != nil {
		text = *newText
	}
	enabled := before.Enabled
	if e.Enabled != nil {
		enabled = *e.Enabled
	}
	if text == before.Text && enabled == before.Enabled {
		return before, nil
	}

	if enabled {
		var total int
		for _, cur := range existing {
			if cur.ID == id {
				total += utf8.RuneCountInString(text)
			} else if cur.Enabled {
				total += utf8.RuneCountInString(cur.Text)
			}
		}
		if total > contourrules.MaxEnabledChars {
			return out, badRequest("active rules on contour %q would total %d characters (limit %d)",
				contourName, total, contourrules.MaxEnabledChars)
		}
	}

	author := before.Author
	if actor := actorOf(ctx); actor != "" {
		author = actor
	}
	row := tx.QueryRow(ctx, `
		UPDATE contour_rules
		SET body = $2, enabled = $3, author = $4, updated_at = now()
		WHERE id = $1
		RETURNING `+contourRuleCols, id, text, enabled, author)
	out, err = scanContourRule(rowOnly{row})
	if err != nil {
		return out, err
	}
	changes := changesOf(normalized(contourRuleFields(before)), normalized(contourRuleFields(out)))
	if len(changes) > 0 {
		if _, err := journal(ctx, tx, journalRow{
			entity:  journalContourRule,
			id:      out.ID,
			name:    contourName,
			op:      OpUpdate,
			changes: changes,
		}); err != nil {
			return contourrules.Rule{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return contourrules.Rule{}, err
	}
	return out, nil
}

// DeleteContourRule deletes rule id and records the deletion in the map journal.
// When expectProfile > 0, deleting a rule of another contour returns ErrForbidden.
func (s *Store) DeleteContourRule(ctx context.Context, id int, expectProfile int) (deleted contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return deleted, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return deleted, err
	}
	defer tx.Rollback(ctx)

	deleted, err = scanContourRule(rowOnly{tx.QueryRow(ctx, `
		SELECT `+contourRuleCols+` FROM contour_rules WHERE id = $1 FOR UPDATE`, id)})
	if err != nil {
		return deleted, missing(err, "there is no contour rule %d", id)
	}
	if expectProfile > 0 && deleted.ProfileID != expectProfile {
		return deleted, fmt.Errorf("%w: rule %d belongs to another contour", ErrForbidden, id)
	}

	var contourName string
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR UPDATE`, deleted.ProfileID).Scan(&contourName); err != nil {
		return deleted, missing(err, "there is no profile %d", deleted.ProfileID)
	}
	remaining, err := lockContourRules(ctx, tx, deleted.ProfileID)
	if err != nil {
		return deleted, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM contour_rules WHERE id = $1`, id); err != nil {
		return deleted, err
	}
	sortIdx := 0
	for _, cur := range remaining {
		if cur.ID == id {
			continue
		}
		if cur.Sort != sortIdx {
			if _, err := tx.Exec(ctx, `UPDATE contour_rules SET sort = $2 WHERE id = $1`, cur.ID, sortIdx); err != nil {
				return deleted, err
			}
		}
		sortIdx++
	}
	if _, err := journal(ctx, tx, journalRow{
		entity:  journalContourRule,
		id:      deleted.ID,
		name:    contourName,
		op:      OpDelete,
		changes: changesOf(normalized(contourRuleFields(deleted)), nil),
	}); err != nil {
		return contourrules.Rule{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return contourrules.Rule{}, err
	}
	return deleted, nil
}

// ReorderContourRules updates sort order of all rules within profileID.
func (s *Store) ReorderContourRules(ctx context.Context, profileID int, ids []int) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var contourName string
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR UPDATE`, profileID).Scan(&contourName); err != nil {
		return missing(err, "there is no profile %d", profileID)
	}
	existing, err := lockContourRules(ctx, tx, profileID)
	if err != nil {
		return err
	}
	existingIDs := make([]int, len(existing))
	for i, cur := range existing {
		existingIDs[i] = cur.ID
	}
	if err := checkSameSet(existingIDs, ids); err != nil {
		return err
	}
	if slices.Equal(existingIDs, ids) {
		return nil
	}
	for i, ruleID := range ids {
		if _, err := tx.Exec(ctx, `UPDATE contour_rules SET sort = $2 WHERE id = $1`, ruleID, i); err != nil {
			return err
		}
	}
	if _, err := journal(ctx, tx, journalRow{
		entity:  journalContourRule,
		id:      profileID,
		name:    contourName,
		op:      OpUpdate,
		changes: []Change{{Key: "order", From: existingIDs, To: ids}},
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MoveContourRule moves rule id to 1-based position within its contour and
// returns the reordered rule list.
func (s *Store) MoveContourRule(ctx context.Context, id int, position int, expectProfile int) (out []contourrules.Rule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	target, err := scanContourRule(rowOnly{tx.QueryRow(ctx, `
		SELECT `+contourRuleCols+` FROM contour_rules WHERE id = $1 FOR UPDATE`, id)})
	if err != nil {
		return nil, missing(err, "there is no contour rule %d", id)
	}
	if expectProfile > 0 && target.ProfileID != expectProfile {
		return nil, fmt.Errorf("%w: rule %d belongs to another contour", ErrForbidden, id)
	}

	var contourName string
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR UPDATE`, target.ProfileID).Scan(&contourName); err != nil {
		return nil, missing(err, "there is no profile %d", target.ProfileID)
	}
	existing, err := lockContourRules(ctx, tx, target.ProfileID)
	if err != nil {
		return nil, err
	}
	if position < 1 || position > len(existing) {
		return nil, badRequest("position must be between 1 and %d", len(existing))
	}

	existingIDs := make([]int, len(existing))
	fromIdx := -1
	for i, cur := range existing {
		existingIDs[i] = cur.ID
		if cur.ID == id {
			fromIdx = i
		}
	}
	if fromIdx < 0 {
		return nil, missing(pgx.ErrNoRows, "there is no contour rule %d", id)
	}
	toIdx := position - 1
	if fromIdx == toIdx {
		return existing, nil
	}

	moved := existing[fromIdx]
	reordered := make([]contourrules.Rule, 0, len(existing))
	for i, cur := range existing {
		if i != fromIdx {
			reordered = append(reordered, cur)
		}
	}
	reordered = slices.Insert(reordered, toIdx, moved)

	newIDs := make([]int, len(reordered))
	for i := range reordered {
		reordered[i].Sort = i
		newIDs[i] = reordered[i].ID
		if _, err := tx.Exec(ctx, `UPDATE contour_rules SET sort = $2 WHERE id = $1`, reordered[i].ID, i); err != nil {
			return nil, err
		}
	}
	if _, err := journal(ctx, tx, journalRow{
		entity:  journalContourRule,
		id:      target.ProfileID,
		name:    contourName,
		op:      OpUpdate,
		changes: []Change{{Key: "order", From: existingIDs, To: newIDs}},
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return reordered, nil
}

func lockContourRules(ctx context.Context, tx pgx.Tx, profileID int) ([]contourrules.Rule, error) {
	rows, err := tx.Query(ctx, `
		SELECT `+contourRuleCols+`
		FROM contour_rules WHERE profile_id = $1 ORDER BY sort, id FOR UPDATE`, profileID)
	if err != nil {
		return nil, err
	}
	rules, err := pgx.CollectRows(rows, scanContourRule)
	if err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []contourrules.Rule{}
	}
	return rules, nil
}

func enabledRuneCount(rules []contourrules.Rule) int {
	total := 0
	for _, r := range rules {
		if r.Enabled {
			total += utf8.RuneCountInString(r.Text)
		}
	}
	return total
}
