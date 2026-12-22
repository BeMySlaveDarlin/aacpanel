package sdk

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// SoleValue returns the value of field's only "=" token. A provider filters
// on one value of most fields; several are checked on the rows.
func (s FilterSet) SoleValue(field string) (string, bool) {
	vals := s.Values(field, FilterOpIs)
	if len(vals) != 1 {
		return "", false
	}
	return vals[0], true
}

// UsesMe reports whether a token of s names the viewer, so the plugin needs
// the viewer's id before it queries.
func (s FilterSet) UsesMe() bool {
	return slices.ContainsFunc(s.Tokens, func(t FilterToken) bool { return t.Value == FilterMe })
}

// Key names s in cache keys. s must be normalized, so one filter has one key.
func (s FilterSet) Key() string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// Only returns the tokens of field, without the text.
func (s FilterSet) Only(field string) FilterSet {
	return FilterSet{Tokens: slices.DeleteFunc(slices.Clone(s.Tokens), func(t FilterToken) bool { return t.Field != field })}
}

// Without returns s without the tokens of field.
func (s FilterSet) Without(field string) FilterSet {
	return FilterSet{Tokens: slices.DeleteFunc(slices.Clone(s.Tokens), func(t FilterToken) bool { return t.Field == field }), Text: s.Text}
}

// IsSpecialFilterValue reports whether v is @me, @none, or @any, which a
// provider query takes as a value only where it has a word for it.
func IsSpecialFilterValue(v string) bool {
	return isSpecialFilterValue(v)
}

// FilterListHolds tells FilterSet.Matches whether a list field of a row
// (labels, reviewers) holds v: @none is an empty list, @any a filled one, and
// a value is compared ignoring case.
func FilterListHolds(list []string, v string) bool {
	switch v {
	case FilterNone:
		return len(list) == 0
	case FilterAny:
		return len(list) > 0
	}
	return slices.ContainsFunc(list, func(item string) bool { return strings.EqualFold(item, v) })
}

// FilterValueHolds is FilterListHolds for a field with one value, such as a
// milestone, where an empty value is an unset field.
func FilterValueHolds(value, v string) bool {
	if value == "" {
		return FilterListHolds(nil, v)
	}
	return FilterListHolds([]string{value}, v)
}

// TextInTitle is the text check on rows: every word of text is somewhere in
// title, ignoring case. Empty text holds for every row.
func TextInTitle(title, text string) bool {
	title = strings.ToLower(title)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if !strings.Contains(title, w) {
			return false
		}
	}
	return true
}

// ParseViewArgs decodes the arguments of a view call into out; no arguments
// leave out as it is.
func ParseViewArgs(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// FilteredList is the rows of a list view with a filter block, kept between
// calls. The block is built on every call, since saved filters and recent
// searches change without the rows changing.
type FilteredList struct {
	Title   string
	Summary string
	Items   []ListItem
}

// Result answers the view: the rows, and the filter block of applied.
func (l *FilteredList) Result(emptyText string, applied *AppliedFilter) *CallResult {
	data := BuildListView(l.Title, emptyText, l.Items)
	data["filter"] = applied.Block(nil)
	return StructuredResult(l.Summary, data)
}

// SortGroupLast moves the rows of group after the rest and keeps the order
// otherwise: the screen orders groups by their first row, so a group of rows
// that matter least would otherwise lead whenever its newest row does.
func SortGroupLast(items []ListItem, group string) {
	rank := func(it ListItem) int {
		if it.Group == group {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(items, func(a, b ListItem) int { return cmp.Compare(rank(a), rank(b)) })
}
