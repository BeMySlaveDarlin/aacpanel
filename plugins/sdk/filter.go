package sdk

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Operators, special values, repeat modes, and value sources of a view filter.
// A token is "field op value"; the plugin declares its fields in the view
// response and turns tokens into a provider query, the panel only draws them.
const (
	FilterOpIs    = "="
	FilterOpIsNot = "!="

	// FilterMe stands for the viewer; the plugin puts the provider's id of the
	// token owner in its place, so one saved filter follows whoever's
	// credentials the instance holds.
	FilterMe = "@me"
	// FilterNone matches an empty field: no assignee, no label, no due date.
	FilterNone = "@none"
	// FilterAny matches a field that holds any value.
	FilterAny = "@any"

	// FilterRepeatOr joins several tokens of one field and operator with OR.
	FilterRepeatOr = "or"
	// FilterRepeatAnd joins them with AND, as labels do.
	FilterRepeatAnd = "and"
	// FilterRepeatNo keeps one token per field: a later one replaces the earlier.
	FilterRepeatNo = "no"

	// FilterValuesSuggest fills the value step from the plugin's filter values tool.
	FilterValuesSuggest = "suggest"
	// FilterValuesEnum fills it from the options listed in the field itself.
	FilterValuesEnum = "enum"
)

// ErrBadFilter marks a filter the plugin cannot apply. The view fails with its
// text instead of answering an empty list, which would read as "nothing matches".
var ErrBadFilter = errors.New("bad_filter")

func badFilter(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrBadFilter}, args...)...)
}

// FilterToken is one condition of a view filter.
type FilterToken struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// FilterSet is the tokens of a filter joined with AND across fields, plus free
// text searched in titles and keys.
type FilterSet struct {
	Tokens []FilterToken `json:"tokens"`
	Text   string        `json:"text"`
}

// FilterField declares one field a view can be filtered by. Fields travel in
// the view response rather than the manifest because they can depend on the
// data: a YouGile board has a field per sticker.
type FilterField struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Icon    string   `json:"icon,omitempty"`
	Ops     []string `json:"ops"`
	Repeat  string   `json:"repeat"`
	Values  string   `json:"values"`
	Options []Option `json:"options,omitempty"`
	Special []string `json:"special"`
}

// FilterArg is the "filter" argument of a list or board view: a token set to
// apply, or the id of a saved filter. A view called without it keeps the
// active filter.
type FilterArg struct {
	Tokens []FilterToken `json:"tokens"`
	Text   string        `json:"text"`
	Saved  string        `json:"saved"`
}

// FilterArgSchema is the inputSchema property for a view's "filter" argument.
func FilterArgSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Filter to apply: tokens and text, or saved with the id of a saved filter. Omitted keeps the active filter.",
		"properties": map[string]any{
			"tokens": filterTokensSchema(),
			"text":   map[string]any{"type": "string", "description": "Free text searched in titles and keys"},
			"saved":  map[string]any{"type": "string", "description": "Id of a built-in or saved filter"},
		},
	}
}

func filterTokensSchema() map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{
			"type":     "object",
			"required": []string{"field", "op", "value"},
			"properties": map[string]any{
				"field": map[string]any{"type": "string"},
				"op":    map[string]any{"type": "string", "enum": []string{FilterOpIs, FilterOpIsNot}},
				"value": map[string]any{"type": "string", "description": "A value, or @me, @none, @any where the field allows it"},
			},
		},
	}
}

// NormalizeFilter checks set against fields and returns it in canonical form:
// tokens trimmed, empty values dropped, duplicates removed, one token per field
// where the field does not repeat, sorted by field order, operator and value.
// Two sets mean the same filter exactly when their normalized forms are equal.
// An unknown field, operator, or special value is ErrBadFilter.
func NormalizeFilter(fields []FilterField, set FilterSet) (FilterSet, error) {
	return normalizeFilter(fields, set, true)
}

// normalizeFilter in lenient mode drops what strict mode refuses: a stored set
// may name a field the view no longer has, such as a sticker removed from a
// board, and the view must still open.
func normalizeFilter(fields []FilterField, set FilterSet, strict bool) (FilterSet, error) {
	index := make(map[string]int, len(fields))
	for i, f := range fields {
		index[f.ID] = i
	}
	out := make([]FilterToken, 0, len(set.Tokens))
	for _, t := range set.Tokens {
		t = FilterToken{Field: strings.TrimSpace(t.Field), Op: strings.TrimSpace(t.Op), Value: strings.TrimSpace(t.Value)}
		if t.Value == "" {
			continue
		}
		i, ok := index[t.Field]
		if !ok {
			if strict {
				return FilterSet{}, badFilter("unknown field %q", t.Field)
			}
			continue
		}
		f := fields[i]
		if !slices.Contains(f.Ops, t.Op) {
			if strict {
				return FilterSet{}, badFilter("field %q does not take operator %q", t.Field, t.Op)
			}
			continue
		}
		if isSpecialFilterValue(t.Value) && !slices.Contains(f.Special, t.Value) {
			if strict {
				return FilterSet{}, badFilter("field %q does not take %s", t.Field, t.Value)
			}
			continue
		}
		if f.Repeat == FilterRepeatNo {
			out = slices.DeleteFunc(out, func(prev FilterToken) bool { return prev.Field == t.Field })
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b FilterToken) int {
		return cmp.Or(
			cmp.Compare(index[a.Field], index[b.Field]),
			cmp.Compare(opRank(a.Op), opRank(b.Op)),
			strings.Compare(a.Value, b.Value),
		)
	})
	return FilterSet{Tokens: out, Text: strings.TrimSpace(set.Text)}, nil
}

func opRank(op string) int {
	if op == FilterOpIs {
		return 0
	}
	return 1
}

func isSpecialFilterValue(v string) bool {
	return v == FilterMe || v == FilterNone || v == FilterAny
}

// Equal reports whether s and other are the same filter. Both must be normalized.
func (s FilterSet) Equal(other FilterSet) bool {
	return s.Text == other.Text && slices.Equal(s.Tokens, other.Tokens)
}

// Empty reports whether s has neither tokens nor text: the view's whole base.
func (s FilterSet) Empty() bool {
	return len(s.Tokens) == 0 && s.Text == ""
}

// ResolveMe returns a copy of s with @me replaced by me, the provider's id of
// the viewer. The plugin queries with the copy and keeps @me in what it stores
// and shows.
func (s FilterSet) ResolveMe(me string) FilterSet {
	out := FilterSet{Tokens: slices.Clone(s.Tokens), Text: s.Text}
	for i := range out.Tokens {
		if out.Tokens[i].Value == FilterMe {
			out.Tokens[i].Value = me
		}
	}
	return out
}

// Values returns the values of the tokens of field with op, in set order.
func (s FilterSet) Values(field, op string) []string {
	var out []string
	for _, t := range s.Tokens {
		if t.Field == field && t.Op == op {
			out = append(out, t.Value)
		}
	}
	return out
}

// Matches reports whether a row passes the tokens of field in s, for filtering
// in the plugin what the provider's query cannot express. holds tells whether
// the row has value in that field, including what @none and @any mean for it.
// "=" tokens pass when any of them holds, or all of them for a field repeating
// with AND; every "!=" token must not hold.
func (s FilterSet) Matches(field FilterField, holds func(value string) bool) bool {
	var is []string
	for _, t := range s.Tokens {
		if t.Field != field.ID {
			continue
		}
		if t.Op == FilterOpIsNot {
			if holds(t.Value) {
				return false
			}
			continue
		}
		is = append(is, t.Value)
	}
	if len(is) == 0 {
		return true
	}
	if field.Repeat == FilterRepeatAnd {
		for _, v := range is {
			if !holds(v) {
				return false
			}
		}
		return true
	}
	return slices.ContainsFunc(is, holds)
}

// FilterLabeler names a value of a suggest field for its chip: a person's name
// in place of a login or id. An empty answer leaves the value as its label.
type FilterLabeler func(field, value string) string

// LabeledToken is a token as the panel draws it: it shows Label and sends Value.
type LabeledToken struct {
	FilterToken
	Label string `json:"label"`
}

// FilterBlockSaved is one pill of the saved filters row.
type FilterBlockSaved struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Builtin bool           `json:"builtin,omitempty"`
	Active  bool           `json:"active,omitempty"`
	Tokens  []LabeledToken `json:"tokens"`
	Text    string         `json:"text"`
}

// FilterBlockRecent is one entry of the recent searches.
type FilterBlockRecent struct {
	Tokens []LabeledToken `json:"tokens"`
	Text   string         `json:"text"`
}

// FilterBlock is the "filter" block of a list or board view response.
type FilterBlock struct {
	Fields []FilterField       `json:"fields"`
	Tokens []LabeledToken      `json:"tokens"`
	Text   string              `json:"text"`
	Saved  []FilterBlockSaved  `json:"saved"`
	Recent []FilterBlockRecent `json:"recent"`
}

// MarshalJSON writes the lists the screen reads as lists even when empty: an
// enum field always carries options, since an enum with none (a board without
// columns, a sticker whose states were all deleted) still has to pass the view
// schema, which requires them.
func (f FilterField) MarshalJSON() ([]byte, error) {
	out := struct {
		ID      string    `json:"id"`
		Title   string    `json:"title"`
		Icon    string    `json:"icon,omitempty"`
		Ops     []string  `json:"ops"`
		Repeat  string    `json:"repeat"`
		Values  string    `json:"values"`
		Options *[]Option `json:"options,omitempty"`
		Special []string  `json:"special"`
	}{ID: f.ID, Title: f.Title, Icon: f.Icon, Ops: f.Ops, Repeat: f.Repeat, Values: f.Values, Special: f.Special}
	if out.Ops == nil {
		out.Ops = []string{}
	}
	if out.Special == nil {
		out.Special = []string{}
	}
	if f.Values == FilterValuesEnum {
		opts := f.Options
		if opts == nil {
			opts = []Option{}
		}
		out.Options = &opts
	}
	return json.Marshal(out)
}

func labelTokens(fields []FilterField, tokens []FilterToken, label FilterLabeler) []LabeledToken {
	out := make([]LabeledToken, len(tokens))
	for i, t := range tokens {
		out[i] = LabeledToken{FilterToken: t, Label: tokenLabel(fields, t, label)}
	}
	return out
}

func tokenLabel(fields []FilterField, t FilterToken, label FilterLabeler) string {
	switch t.Value {
	case FilterMe:
		return "me"
	case FilterNone:
		return "None"
	case FilterAny:
		return "Any"
	}
	for _, f := range fields {
		if f.ID != t.Field {
			continue
		}
		for _, o := range f.Options {
			if o.Value == t.Value && o.Label != "" {
				return o.Label
			}
		}
	}
	if label != nil {
		if l := strings.TrimSpace(label(t.Field, t.Value)); l != "" {
			return l
		}
	}
	return t.Value
}

// MarshalJSON writes an Option in the options.schema.json shape, so a field's
// enum options read the same as a settings options answer.
func (o Option) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Map())
}
