package sdk

import (
	"encoding/json"
	"slices"
	"testing"

	"aacpanel/internal/plugin"
)

func TestFilterSetSoleValueTakesOneIsValue(t *testing.T) {
	set := FilterSet{Tokens: []FilterToken{
		tk("author", FilterOpIs, "alice"), tk("author", FilterOpIsNot, "bob"),
		tk("label", FilterOpIs, "bug"), tk("label", FilterOpIs, "wip"),
	}}
	if v, ok := set.SoleValue("author"); !ok || v != "alice" {
		t.Fatalf("SoleValue(author) = %q %v, want alice: a != token is not a value to ask for", v, ok)
	}
	if v, ok := set.SoleValue("label"); ok {
		t.Fatalf("SoleValue(label) = %q, want none of two values", v)
	}
	if _, ok := set.SoleValue("milestone"); ok {
		t.Fatal("SoleValue of a field without tokens must be none")
	}
}

func TestFilterSetSubsetsAndKey(t *testing.T) {
	set := FilterSet{Tokens: []FilterToken{tk("involves", FilterOpIs, FilterMe), tk("status", FilterOpIs, "failure")}, Text: "login"}
	if !set.UsesMe() || set.Without("involves").UsesMe() {
		t.Fatalf("UsesMe: %v, without involves %v", set.UsesMe(), set.Without("involves").UsesMe())
	}
	only := set.Only("involves")
	if !slices.Equal(only.Tokens, []FilterToken{tk("involves", FilterOpIs, FilterMe)}) || only.Text != "" {
		t.Fatalf("Only(involves) = %+v", only)
	}
	without := set.Without("involves")
	if !slices.Equal(without.Tokens, []FilterToken{tk("status", FilterOpIs, "failure")}) || without.Text != "login" {
		t.Fatalf("Without(involves) = %+v", without)
	}
	if len(set.Tokens) != 2 || set.Tokens[0].Field != "involves" {
		t.Fatalf("Only and Without changed the set itself: %+v", set)
	}
	same := FilterSet{Tokens: []FilterToken{tk("involves", FilterOpIs, FilterMe), tk("status", FilterOpIs, "failure")}, Text: "login"}
	if set.Key() != same.Key() || set.Key() == without.Key() || set.Key() == (FilterSet{Tokens: set.Tokens}).Key() {
		t.Fatal("Key must be equal for equal sets and differ when a token or the text differs")
	}
}

func TestFilterListAndValueHold(t *testing.T) {
	for _, tc := range []struct {
		list []string
		v    string
		want bool
	}{
		{nil, FilterNone, true},
		{[]string{"bug"}, FilterNone, false},
		{nil, FilterAny, false},
		{[]string{"bug"}, FilterAny, true},
		{[]string{"Bug", "wip"}, "bug", true},
		{[]string{"wip"}, "bug", false},
	} {
		if got := FilterListHolds(tc.list, tc.v); got != tc.want {
			t.Fatalf("FilterListHolds(%v, %q) = %v, want %v", tc.list, tc.v, got, tc.want)
		}
	}
	if !FilterValueHolds("", FilterNone) || FilterValueHolds("", FilterAny) || !FilterValueHolds("Q1", FilterAny) ||
		!FilterValueHolds("Q1", "q1") || FilterValueHolds("", "") {
		t.Fatal("FilterValueHolds must read an empty value as an unset field")
	}
}

func TestTextInTitleNeedsEveryWord(t *testing.T) {
	if !TextInTitle("OAuth retry backoff", "") || !TextInTitle("OAuth retry backoff", "  RETRY oauth ") {
		t.Fatal("every word, any order, any case, must hold")
	}
	if TextInTitle("OAuth retry backoff", "retry webhook") {
		t.Fatal("a word missing from the title must fail the row")
	}
}

func TestParseViewArgs(t *testing.T) {
	args := struct {
		Repo string `json:"repo"`
	}{Repo: "kept"}
	if err := ParseViewArgs(nil, &args); err != nil || args.Repo != "kept" {
		t.Fatalf("no arguments: %v %+v", err, args)
	}
	if err := ParseViewArgs(json.RawMessage(`{"repo":"acme/x"}`), &args); err != nil || args.Repo != "acme/x" {
		t.Fatalf("arguments: %v %+v", err, args)
	}
	if err := ParseViewArgs(json.RawMessage(`{"repo":1}`), &args); err == nil {
		t.Fatal("arguments of the wrong shape must fail the view")
	}
}

func TestSortGroupLastKeepsTheOrderOfTheRest(t *testing.T) {
	items := []ListItem{{ID: "1", Group: "Other"}, {ID: "2", Group: "Mine"}, {ID: "3", Group: "Other"}, {ID: "4", Group: "Review"}, {ID: "5"}}
	SortGroupLast(items, "Other")
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"2", "4", "5", "1", "3"}) {
		t.Fatalf("order = %v", ids)
	}
}

func TestFilteredListResultCarriesTheBlock(t *testing.T) {
	view := FilterView{ID: "prs", Fields: []FilterField{{ID: "author", Title: "Author", Ops: []string{FilterOpIs}, Repeat: FilterRepeatOr, Values: FilterValuesSuggest, Special: []string{FilterMe}}},
		Builtins: []SavedFilter{{ID: "mine", Name: "Mine", Tokens: []FilterToken{tk("author", FilterOpIs, FilterMe)}}}}
	t.Setenv(EnvStateDir, "")
	applied, err := NewFilterStore(nil).Resolve(view, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := &FilteredList{Title: "Pull Requests", Summary: "1 pull request", Items: []ListItem{{ID: "acme/x#1", Title: "Fix"}}}
	res := list.Result("Nothing here.", applied)
	raw, _ := json.Marshal(res.Structured)
	if err := plugin.ValidateView(plugin.KindList, raw); err != nil {
		t.Fatalf("result fails the list schema: %v\n%s", err, raw)
	}
	var out struct {
		Title  string `json:"title"`
		Items  []any  `json:"items"`
		Filter struct {
			Saved []FilterBlockSaved `json:"saved"`
		} `json:"filter"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Title != "Pull Requests" || len(out.Items) != 1 || len(out.Filter.Saved) != 1 || !out.Filter.Saved[0].Active {
		t.Fatalf("result = %s", raw)
	}
}
