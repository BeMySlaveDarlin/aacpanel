package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/plugin"
)

func tk(field, op, value string) FilterToken {
	return FilterToken{Field: field, Op: op, Value: value}
}

var testFilterFields = []FilterField{
	{ID: "assignee", Title: "Assignee", Icon: "person", Ops: []string{FilterOpIs, FilterOpIsNot}, Repeat: FilterRepeatOr, Values: FilterValuesSuggest, Special: []string{FilterMe, FilterNone, FilterAny}},
	{ID: "label", Title: "Label", Icon: "tag", Ops: []string{FilterOpIs, FilterOpIsNot}, Repeat: FilterRepeatAnd, Values: FilterValuesSuggest, Special: []string{FilterNone}},
	{ID: "draft", Title: "Draft", Ops: []string{FilterOpIs}, Repeat: FilterRepeatNo, Values: FilterValuesEnum, Options: []Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}},
}

var testFilterView = FilterView{
	ID:     "prs",
	Fields: testFilterFields,
	Builtins: []SavedFilter{
		{ID: "mine", Name: "Mine", Tokens: []FilterToken{tk("assignee", "=", FilterMe)}},
		{ID: "unassigned", Name: "Unassigned", Tokens: []FilterToken{tk("assignee", "=", FilterNone)}},
	},
}

func newTestFilterStore(t *testing.T) (*FilterStore, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(EnvStateDir, dir)
	return NewFilterStore(nil), filepath.Join(dir, FilterFileName)
}

func resolveTokens(t *testing.T, s *FilterStore, tokens []FilterToken, text string) *AppliedFilter {
	t.Helper()
	applied, err := s.Resolve(testFilterView, &FilterArg{Tokens: tokens, Text: text})
	if err != nil {
		t.Fatalf("Resolve(%v, %q): %v", tokens, text, err)
	}
	return applied
}

func resolveStored(t *testing.T, s *FilterStore) *AppliedFilter {
	t.Helper()
	applied, err := s.Resolve(testFilterView, nil)
	if err != nil {
		t.Fatalf("Resolve(nil): %v", err)
	}
	return applied
}

func activeIDs(b FilterBlock) []string {
	var out []string
	for _, s := range b.Saved {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
}

func recentTexts(b FilterBlock) []string {
	out := []string{}
	for _, r := range b.Recent {
		var parts []string
		for _, t := range r.Tokens {
			parts = append(parts, t.Field+t.Op+t.Value)
		}
		out = append(out, strings.Join(parts, "&")+"|"+r.Text)
	}
	return out
}

func saveFilter(t *testing.T, s *FilterStore, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := s.SaveFilterTool(staticFilterView).Call(context.Background(), raw)
	if err != nil {
		t.Fatalf("save_filter(%v): %v", args, err)
	}
	return res.Structured.(filterActionResult).FilterID
}

func staticFilterView(_ context.Context, id string) (FilterView, error) {
	if id != testFilterView.ID {
		return FilterView{}, fmt.Errorf("view %q has no filter", id)
	}
	return testFilterView, nil
}

func TestNormalizeFilterIsCanonical(t *testing.T) {
	got, err := NormalizeFilter(testFilterFields, FilterSet{
		Tokens: []FilterToken{
			tk("draft", "=", "yes"),
			tk(" label ", " = ", " bug "),
			tk("assignee", "!=", "bob"),
			tk("assignee", "=", "carol"),
			tk("assignee", "=", FilterMe),
			tk("label", "=", "bug"),
			tk("label", "=", ""),
			tk("assignee", "=", "carol"),
			tk("draft", "=", "no"),
		},
		Text: "  login  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := FilterSet{
		Tokens: []FilterToken{
			tk("assignee", "=", FilterMe),
			tk("assignee", "=", "carol"),
			tk("assignee", "!=", "bob"),
			tk("label", "=", "bug"),
			tk("draft", "=", "no"),
		},
		Text: "login",
	}
	if !got.Equal(want) {
		t.Fatalf("normalized = %+v\nwant %+v", got, want)
	}

	// The same filter written in another order and with repeats is equal.
	again, err := NormalizeFilter(testFilterFields, FilterSet{
		Tokens: []FilterToken{tk("draft", "=", "no"), tk("label", "=", "bug"), tk("assignee", "=", "carol"), tk("assignee", "!=", "bob"), tk("assignee", "=", FilterMe)},
		Text:   "login",
	})
	if err != nil || !again.Equal(got) {
		t.Fatalf("reordered set normalized to %+v (err %v), want %+v", again, err, got)
	}

	empty, err := NormalizeFilter(testFilterFields, FilterSet{})
	if err != nil || empty.Tokens == nil || !empty.Empty() {
		t.Fatalf("empty set normalized to %+v (err %v): tokens must be an empty list", empty, err)
	}
}

func TestNormalizeFilterRefusesWhatTheViewCannotApply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token FilterToken
		want  string
	}{
		{"unknown field", tk("milestone", "=", "v2"), `unknown field "milestone"`},
		{"unknown operator", tk("label", "~", "bug"), `does not take operator "~"`},
		{"operator the field lacks", tk("draft", "!=", "yes"), `does not take operator "!="`},
		{"special value the field lacks", tk("label", "=", FilterMe), "does not take @me"},
		{"any on a field without it", tk("label", "=", FilterAny), "does not take @any"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeFilter(testFilterFields, FilterSet{Tokens: []FilterToken{tc.token}})
			if !errors.Is(err, ErrBadFilter) || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "bad_filter: ") {
				t.Fatalf("NormalizeFilter(%+v) = %v, want bad_filter naming %q", tc.token, err, tc.want)
			}
		})
	}
}

func TestFilterResolveMeKeepsTheStoredSet(t *testing.T) {
	set := FilterSet{Tokens: []FilterToken{tk("assignee", "=", FilterMe), tk("assignee", "!=", "bob")}, Text: "x"}
	got := set.ResolveMe("user-alice")
	if got.Tokens[0].Value != "user-alice" || got.Tokens[1].Value != "bob" || got.Text != "x" {
		t.Fatalf("ResolveMe = %+v", got)
	}
	if set.Tokens[0].Value != FilterMe {
		t.Fatalf("ResolveMe changed the stored set: %+v", set)
	}
	if vals := got.Values("assignee", FilterOpIs); !slices.Equal(vals, []string{"user-alice"}) {
		t.Fatalf("Values(assignee, =) = %v", vals)
	}
}

func TestFilterMatchesJoinsTokensByRepeat(t *testing.T) {
	assignee, label := testFilterFields[0], testFilterFields[1]
	row := map[string][]string{"assignee": {"alice"}, "label": {"bug", "ui"}}
	holds := func(field string) func(string) bool {
		return func(v string) bool {
			switch v {
			case FilterNone:
				return len(row[field]) == 0
			case FilterAny:
				return len(row[field]) > 0
			}
			return slices.Contains(row[field], v)
		}
	}
	for _, tc := range []struct {
		name   string
		field  FilterField
		tokens []FilterToken
		want   bool
	}{
		{"no tokens of the field", assignee, []FilterToken{tk("label", "=", "docs")}, true},
		{"or: one of two holds", assignee, []FilterToken{tk("assignee", "=", "bob"), tk("assignee", "=", "alice")}, true},
		{"or: none holds", assignee, []FilterToken{tk("assignee", "=", "bob")}, false},
		{"and: both hold", label, []FilterToken{tk("label", "=", "bug"), tk("label", "=", "ui")}, true},
		{"and: one fails", label, []FilterToken{tk("label", "=", "bug"), tk("label", "=", "docs")}, false},
		{"not: excluded value", assignee, []FilterToken{tk("assignee", "!=", "alice")}, false},
		{"not: other value", assignee, []FilterToken{tk("assignee", "!=", "bob")}, true},
		{"none on a filled field", assignee, []FilterToken{tk("assignee", "=", FilterNone)}, false},
		{"any on a filled field", assignee, []FilterToken{tk("assignee", "=", FilterAny)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := FilterSet{Tokens: tc.tokens}
			if got := set.Matches(tc.field, holds(tc.field.ID)); got != tc.want {
				t.Fatalf("Matches = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFilterStoreDefaultsToTheFirstBuiltin(t *testing.T) {
	s, _ := newTestFilterStore(t)
	applied := resolveStored(t, s)
	if !applied.Set.Equal(FilterSet{Tokens: []FilterToken{tk("assignee", "=", FilterMe)}, Text: ""}) {
		t.Fatalf("empty store applies %+v, want the mine built-in", applied.Set)
	}
	b := applied.Block(nil)
	if len(b.Saved) != 2 || b.Saved[0].ID != "mine" || !b.Saved[0].Builtin || b.Saved[1].ID != "unassigned" || !b.Saved[1].Builtin {
		t.Fatalf("built-in filters must come first: %+v", b.Saved)
	}
	if got := activeIDs(b); !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("active pills = %v, want [mine]", got)
	}
	if len(b.Tokens) != 1 || b.Tokens[0].Label != "me" || b.Tokens[0].Value != FilterMe {
		t.Fatalf("tokens of the default = %+v, want @me labelled me", b.Tokens)
	}
}

// A pill lights up only when the applied set equals its set exactly.
func TestFilterStoreActiveOnlyOnExactMatch(t *testing.T) {
	s, _ := newTestFilterStore(t)
	bugs := saveFilter(t, s, map[string]any{
		"view":   "prs",
		"name":   "My bugs",
		"tokens": []FilterToken{tk("assignee", "=", FilterMe), tk("label", "=", "bug")},
		"text":   "crash",
	})

	for _, tc := range []struct {
		name   string
		tokens []FilterToken
		text   string
		want   []string
	}{
		{"same set, other order, repeated", []FilterToken{tk("label", "=", "bug"), tk("assignee", "=", FilterMe), tk("label", "=", "bug")}, " crash ", []string{bugs}},
		{"one token more", []FilterToken{tk("assignee", "=", FilterMe), tk("label", "=", "bug"), tk("draft", "=", "no")}, "crash", nil},
		{"one token less", []FilterToken{tk("assignee", "=", FilterMe)}, "crash", nil},
		{"same tokens, other text", []FilterToken{tk("assignee", "=", FilterMe), tk("label", "=", "bug")}, "", nil},
		{"same tokens, other operator", []FilterToken{tk("assignee", "=", FilterMe), tk("label", "!=", "bug")}, "crash", nil},
		{"equal to a built-in", []FilterToken{tk("assignee", "=", FilterMe)}, "", []string{"mine"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := resolveTokens(t, s, tc.tokens, tc.text).Block(nil)
			if got := activeIDs(b); !slices.Equal(got, tc.want) {
				t.Fatalf("active pills = %v, want %v", got, tc.want)
			}
			// The view called again without arguments keeps the same answer.
			if got := activeIDs(resolveStored(t, s).Block(nil)); !slices.Equal(got, tc.want) {
				t.Fatalf("stored active pills = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFilterStoreRecentSearches(t *testing.T) {
	s, _ := newTestFilterStore(t)
	saveFilter(t, s, map[string]any{"view": "prs", "name": "Docs", "tokens": []FilterToken{tk("label", "=", "docs")}})

	resolveTokens(t, s, []FilterToken{tk("label", "=", "bug")}, "")
	resolveTokens(t, s, []FilterToken{tk("assignee", "=", "bob")}, "login")
	resolveTokens(t, s, []FilterToken{tk("label", "=", "bug")}, "")
	resolveTokens(t, s, []FilterToken{tk("label", "=", "docs")}, "")      // equal to a saved filter
	resolveTokens(t, s, []FilterToken{tk("assignee", "=", FilterMe)}, "") // equal to a built-in
	resolveTokens(t, s, nil, "  ")                                        // the whole base
	if _, err := s.Resolve(testFilterView, &FilterArg{Saved: "unassigned"}); err != nil {
		t.Fatal(err)
	}

	got := recentTexts(resolveStored(t, s).Block(nil))
	want := []string{"label=bug|", "assignee=bob|login"}
	if !slices.Equal(got, want) {
		t.Fatalf("recent = %v, want newest first without repeats or saved sets: %v", got, want)
	}

	// A set saved after it was searched leaves the recent list.
	saveFilter(t, s, map[string]any{"view": "prs", "name": "Bugs", "tokens": []FilterToken{tk("label", "=", "bug")}})
	if got := recentTexts(resolveStored(t, s).Block(nil)); !slices.Equal(got, []string{"assignee=bob|login"}) {
		t.Fatalf("recent after saving its set = %v", got)
	}

	for i := range MaxRecentFilters + 3 {
		resolveTokens(t, s, nil, fmt.Sprintf("q%02d", i))
	}
	got = recentTexts(resolveStored(t, s).Block(nil))
	if len(got) != MaxRecentFilters || got[0] != fmt.Sprintf("|q%02d", MaxRecentFilters+2) {
		t.Fatalf("recent holds %d entries starting %q, want %d newest first", len(got), got[0], MaxRecentFilters)
	}
}

// Applying a set equal to a saved or built-in filter is not a search: it
// stays out of the stored recent list, so it neither shows there nor costs
// an older search its place under the cap.
func TestFilterStoreRecentSkipsSavedSets(t *testing.T) {
	s, path := newTestFilterStore(t)
	saveFilter(t, s, map[string]any{"view": "prs", "name": "Docs", "tokens": []FilterToken{tk("label", "=", "docs")}})
	for i := range MaxRecentFilters {
		resolveTokens(t, s, nil, fmt.Sprintf("q%02d", i))
	}
	full := recentTexts(resolveStored(t, s).Block(nil))

	resolveTokens(t, s, []FilterToken{tk("label", "=", "docs")}, "")      // the saved Docs
	resolveTokens(t, s, []FilterToken{tk("assignee", "=", FilterMe)}, "") // the built-in Mine
	if got := recentTexts(resolveStored(t, s).Block(nil)); !slices.Equal(got, full) {
		t.Fatalf("recent after applying saved sets = %v, want it unchanged: %v", got, full)
	}
	var file FilterFile
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	stored := file.Views["prs"].Recent
	for _, saved := range []FilterSet{
		{Tokens: []FilterToken{tk("label", "=", "docs")}, Text: ""},
		{Tokens: []FilterToken{tk("assignee", "=", FilterMe)}, Text: ""},
	} {
		if slices.ContainsFunc(stored, func(r FilterSet) bool { return testFilterView.lenient(r).Equal(saved) }) {
			t.Fatalf("stored recent holds the saved set %+v: %+v", saved, stored)
		}
	}

	// A set no filter describes does enter, at the top, and pushes the oldest out.
	resolveTokens(t, s, []FilterToken{tk("label", "=", "bug")}, "")
	got := recentTexts(resolveStored(t, s).Block(nil))
	if len(got) != MaxRecentFilters || got[0] != "label=bug|" || slices.Contains(got, "|q00") {
		t.Fatalf("recent after a new search = %v", got)
	}
}

func TestFilterStoreAppliesSavedByID(t *testing.T) {
	s, path := newTestFilterStore(t)
	id := saveFilter(t, s, map[string]any{"view": "prs", "name": "Drafts", "tokens": []FilterToken{tk("draft", "=", "yes")}})
	resolveTokens(t, s, []FilterToken{tk("label", "=", "bug")}, "")

	applied, err := s.Resolve(testFilterView, &FilterArg{Saved: id})
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Set.Equal(FilterSet{Tokens: []FilterToken{tk("draft", "=", "yes")}, Text: ""}) {
		t.Fatalf("saved %s applied %+v", id, applied.Set)
	}
	if got := activeIDs(applied.Block(nil)); !slices.Equal(got, []string{id}) {
		t.Fatalf("active = %v, want [%s]", got, id)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"saved": "`+id+`"`) {
		t.Fatalf("active saved id not stored: %s", raw)
	}

	// An id that no longer exists falls back to the default built-in.
	applied, err = s.Resolve(testFilterView, &FilterArg{Saved: "f_gone"})
	if err != nil {
		t.Fatal(err)
	}
	if got := activeIDs(applied.Block(nil)); !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("unknown saved id activated %v, want [mine]", got)
	}

	if _, err := s.Resolve(testFilterView, &FilterArg{Saved: id, Text: "x"}); !errors.Is(err, ErrBadFilter) {
		t.Fatalf("saved together with text = %v, want bad_filter", err)
	}
	before, _ := os.ReadFile(path)
	if _, err := s.Resolve(testFilterView, &FilterArg{Tokens: []FilterToken{tk("reviewer", "=", "bob")}}); !errors.Is(err, ErrBadFilter) {
		t.Fatalf("unknown field = %v, want bad_filter", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a refused filter changed the store")
	}
}

func TestFilterStoreFileIsAtomicAndSurvivesDamage(t *testing.T) {
	s, path := newTestFilterStore(t)
	id := saveFilter(t, s, map[string]any{"view": "prs", "name": "One", "tokens": []FilterToken{tk("label", "=", "bug")}})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	ino := info.Sys().(*syscall.Stat_t).Ino
	saveFilter(t, s, map[string]any{"view": "prs", "id": id, "name": "Renamed", "tokens": []FilterToken{tk("label", "=", "ui")}})
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Sys().(*syscall.Stat_t).Ino == ino {
		t.Fatal("filters.json was rewritten in place, want a temp file renamed over it")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".filters-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	var file FilterFile
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != FilterFileVersion || len(file.Views["prs"].Saved) != 1 || file.Views["prs"].Saved[0].Name != "Renamed" {
		t.Fatalf("stored file = %s (err %v)", raw, err)
	}

	for _, damaged := range []string{"{broken json", `{"version":99,"views":{"prs":{"saved":[{"id":"f_1","name":"X"}]}}}`, `{"version":1,"active":"f_1","filters":[]}`} {
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		b := resolveStored(t, s).Block(nil)
		if len(b.Saved) != 2 || !slices.Equal(activeIDs(b), []string{"mine"}) {
			t.Fatalf("store %q read as %+v, want an empty store", damaged, b.Saved)
		}
	}
}

func TestFilterStoreCaps(t *testing.T) {
	s, _ := newTestFilterStore(t)
	call := func(tool Tool, args map[string]any) error {
		raw, _ := json.Marshal(args)
		_, err := tool.Call(context.Background(), raw)
		return err
	}
	save, del := s.SaveFilterTool(staticFilterView), s.DeleteFilterTool(staticFilterView)

	name40 := strings.Repeat("\u0416", MaxFilterNameRunes)
	first := saveFilter(t, s, map[string]any{"view": "prs", "name": name40})
	for _, bad := range []map[string]any{
		{"view": "prs", "name": name40 + "x"},
		{"view": "prs", "name": "   "},
		{"view": "prs", "id": "mine", "name": "Nope"},
		{"view": "prs", "id": "f_missing", "name": "Nope"},
		{"view": "runs", "name": "Nope"},
		{"view": "prs", "name": "Bad", "tokens": []FilterToken{tk("draft", "=", FilterNone)}},
	} {
		if err := call(save, bad); err == nil {
			t.Fatalf("save_filter(%v) succeeded, want an error", bad)
		}
	}
	for i := 2; i <= MaxSavedFilters; i++ {
		saveFilter(t, s, map[string]any{"view": "prs", "name": fmt.Sprintf("F%d", i)})
	}
	if err := call(save, map[string]any{"view": "prs", "name": "Too many"}); err == nil || !strings.Contains(err.Error(), "maximum of 20") {
		t.Fatalf("21st saved filter = %v, want the cap", err)
	}
	saveFilter(t, s, map[string]any{"view": "prs", "id": first, "name": "Still editable"})

	if err := call(del, map[string]any{"view": "prs", "id": "mine"}); err == nil {
		t.Fatal("deleting a built-in succeeded")
	}
	if err := call(del, map[string]any{"view": "prs", "id": "f_missing"}); err == nil {
		t.Fatal("deleting a missing filter succeeded")
	}
	// first is active after its update: deleting it makes the default active.
	if err := call(del, map[string]any{"view": "prs", "id": first}); err != nil {
		t.Fatal(err)
	}
	b := resolveStored(t, s).Block(nil)
	if !slices.Equal(activeIDs(b), []string{"mine"}) || len(b.Saved) != 2+MaxSavedFilters-1 {
		t.Fatalf("after deleting the active filter: active %v, %d pills", activeIDs(b), len(b.Saved))
	}
}

func TestFilterStoreMigratesVersionOne(t *testing.T) {
	_, path := newTestFilterStore(t)
	v1 := `{"version":1,"active":"f_1","filters":[{"id":"f_1","name":"Old"}]}`
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s := NewFilterStore(func(raw []byte) (*FilterFile, error) {
		calls++
		if string(raw) != v1 {
			t.Fatalf("migration got %s", raw)
		}
		return &FilterFile{Views: map[string]*FilterViewState{"prs": {
			Active: &ActiveFilter{Saved: "f_1"},
			Saved:  []SavedFilter{{ID: "f_1", Name: "Old", Tokens: []FilterToken{tk("label", "=", "bug")}}},
		}}}, nil
	})
	b := resolveStored(t, s).Block(nil)
	if !slices.Equal(activeIDs(b), []string{"f_1"}) || b.Saved[2].Title != "Old" {
		t.Fatalf("migrated filters read as %+v", b.Saved)
	}
	resolveStored(t, s)
	if calls != 1 {
		t.Fatalf("migration ran %d times, want once: the converted file replaces version 1", calls)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"version": 2`) {
		t.Fatalf("file after migration = %s", raw)
	}

	// A conversion that fails leaves the version 1 file for another try.
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	failing := NewFilterStore(func([]byte) (*FilterFile, error) { return nil, errors.New("unreadable") })
	if b := resolveStored(t, failing).Block(nil); len(b.Saved) != 2 {
		t.Fatalf("failed migration read as %+v, want an empty store", b.Saved)
	}
	if raw, _ := os.ReadFile(path); string(raw) != v1 {
		t.Fatalf("failed migration changed the file: %s", raw)
	}
}

func TestFilterBlockShape(t *testing.T) {
	s, _ := newTestFilterStore(t)
	applied := resolveTokens(t, s, []FilterToken{
		tk("assignee", "=", FilterMe), tk("assignee", "=", "u-17"), tk("assignee", "!=", FilterNone),
		tk("label", "=", "bug"), tk("draft", "=", "no"),
	}, "login")
	b := applied.Block(func(field, value string) string {
		if field == "assignee" && value == "u-17" {
			return "Alex Kim"
		}
		return ""
	})
	labels := make([]string, len(b.Tokens))
	for i, t := range b.Tokens {
		labels[i] = t.Label
	}
	if want := []string{"me", "Alex Kim", "None", "bug", "No"}; !slices.Equal(labels, want) {
		t.Fatalf("token labels = %v, want %v", labels, want)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var shape struct {
		Fields []map[string]json.RawMessage `json:"fields"`
		Saved  []map[string]json.RawMessage `json:"saved"`
		Recent []map[string]json.RawMessage `json:"recent"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatal(err)
	}
	if string(shape.Fields[1]["special"]) != `["@none"]` || string(shape.Fields[2]["special"]) != "[]" {
		t.Fatalf("special must travel as a list: %s", raw)
	}
	if _, has := shape.Fields[0]["options"]; has {
		t.Fatalf("a suggest field carries no options: %s", shape.Fields[0])
	}
	if string(shape.Fields[2]["options"]) != `[{"group":"","hint":"","label":"Yes","suggested":false,"unavailable":false,"value":"yes"},{"group":"","hint":"","label":"No","suggested":false,"unavailable":false,"value":"no"}]` {
		t.Fatalf("enum options = %s", shape.Fields[2]["options"])
	}
	if _, has := shape.Saved[1]["active"]; has || string(shape.Saved[0]["builtin"]) != "true" || string(shape.Saved[0]["tokens"]) == "null" {
		t.Fatalf("saved pills = %s", raw)
	}
	if len(shape.Recent) != 1 || string(shape.Recent[0]["text"]) != `"login"` {
		t.Fatalf("recent = %s", raw)
	}
}

// The block a plugin builds passes the panel's view schema even where its
// lists are empty: an enum field whose options are all gone (a board without
// columns, a sticker without states) and a view that declares no fields.
func TestFilterBlockPassesTheViewSchema(t *testing.T) {
	for _, view := range []FilterView{
		testFilterView,
		{ID: "board", Fields: []FilterField{
			{ID: "column", Title: "Column", Ops: []string{FilterOpIs}, Repeat: FilterRepeatOr, Values: FilterValuesEnum},
			{ID: "sticker:s1", Title: "Priority", Ops: []string{FilterOpIs}, Repeat: FilterRepeatOr, Values: FilterValuesEnum, Options: []Option{}, Special: []string{FilterNone}},
		}},
		{ID: "bare"},
	} {
		s, _ := newTestFilterStore(t)
		applied, err := s.Resolve(view, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"items": []any{}, "filter": applied.Block(nil)})
		if err != nil {
			t.Fatal(err)
		}
		if err := plugin.ValidateView(plugin.KindList, raw); err != nil {
			t.Fatalf("view %s: %v\n%s", view.ID, err, raw)
		}
	}
}

func TestFilterValueCacheAsksTheProviderOncePerTTL(t *testing.T) {
	c := NewFilterValueCache()
	loads := 0
	load := func(context.Context) ([]Option, error) {
		loads++
		return []Option{{Value: "u1", Label: "Alex Kim"}}, nil
	}
	for range 3 {
		opts, err := c.Options(context.Background(), "people", load)
		if err != nil || len(opts) != 1 {
			t.Fatalf("Options = %v, %v", opts, err)
		}
	}
	if loads != 1 {
		t.Fatalf("reference list loaded %d times within the TTL, want 1", loads)
	}
	c.cache.now = func() time.Time { return time.Now().Add(FilterValuesTTL + time.Second) }
	if _, err := c.Options(context.Background(), "people", load); err != nil || loads != 2 {
		t.Fatalf("after the TTL: loads %d, err %v", loads, err)
	}

	failures := 0
	failing := func(context.Context) ([]Option, error) { failures++; return nil, errors.New("rate limited") }
	for range 2 {
		if _, err := c.Options(context.Background(), "labels", failing); err == nil {
			t.Fatal("a failed load answered without an error")
		}
	}
	if failures != 2 {
		t.Fatalf("a failed load was kept: %d loads for two calls", failures)
	}
}

func TestFilterValuesResultPutsMeFirst(t *testing.T) {
	people := []Option{
		{Value: "u-alex", Label: "Alex Kim", Hint: "alex@example.org"},
		{Value: "u-maria", Label: "Maria Lopez", Hint: "maria@example.org"},
	}
	values := func(field FilterField, query string) []string {
		var payload struct {
			Options []struct {
				Value string `json:"value"`
			} `json:"options"`
		}
		raw, _ := json.Marshal(FilterValuesResult(field, people, query).Structured)
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, o := range payload.Options {
			out = append(out, o.Value)
		}
		return out
	}
	assignee := testFilterFields[0]
	for _, tc := range []struct {
		field FilterField
		query string
		want  []string
	}{
		{assignee, "", []string{FilterMe, "u-alex", "u-maria"}},
		{assignee, "ME", []string{FilterMe}},
		{assignee, "lop", []string{"u-maria"}},
		{assignee, "alex@", []string{"u-alex"}},
		{testFilterFields[1], "", []string{"u-alex", "u-maria"}},
	} {
		if got := values(tc.field, tc.query); !slices.Equal(got, tc.want) {
			t.Fatalf("values(%s, %q) = %v, want %v", tc.field.ID, tc.query, got, tc.want)
		}
	}

	many := make([]Option, 120)
	for i := range many {
		many[i] = Option{Value: fmt.Sprintf("u%03d", i), Label: fmt.Sprintf("User %03d", i)}
	}
	res := FilterValuesResult(assignee, many, "")
	if n := len(res.Structured.(map[string]any)["options"].([]map[string]any)); n != MaxFilterValues {
		t.Fatalf("answer holds %d values, want %d", n, MaxFilterValues)
	}
}
