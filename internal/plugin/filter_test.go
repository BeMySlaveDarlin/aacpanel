package plugin

import (
	"slices"
	"strings"
	"testing"
)

func TestValidateViewFilterBlock(t *testing.T) {
	const fields = `"fields": [
		{"id": "author", "title": "Author", "icon": "person", "ops": ["=", "!="], "repeat": "or", "values": "suggest", "special": ["@me"]},
		{"id": "draft", "title": "Draft", "ops": ["="], "repeat": "no", "values": "enum",
		 "options": [{"value": "yes", "label": "Yes"}, {"value": "no", "label": "No", "group": "", "hint": "", "suggested": false, "unavailable": false}], "special": []}
	]`
	withFilter := func(kind, filter string) string {
		if kind == KindBoard {
			return `{"columns": [], "filter": {` + filter + `}}`
		}
		return `{"items": [], "filter": {` + filter + `}}`
	}
	valid := fields + `,
		"tokens": [{"field": "author", "op": "=", "value": "@me", "label": "me"}, {"field": "draft", "op": "=", "value": "no"}],
		"text": "login",
		"saved": [
			{"id": "mine", "title": "Mine", "builtin": true, "active": true, "tokens": [{"field": "author", "op": "=", "value": "@me", "label": "me"}], "text": ""},
			{"id": "f_3k9a", "title": "My drafts", "tokens": [{"field": "draft", "op": "=", "value": "yes", "label": "Yes"}], "text": ""}
		],
		"recent": [{"tokens": [{"field": "author", "op": "!=", "value": "octocat", "label": "octocat"}], "text": "login"}]`
	for _, kind := range []string{KindList, KindBoard} {
		if err := ValidateView(kind, []byte(withFilter(kind, valid))); err != nil {
			t.Fatalf("%s with a filter block: %v", kind, err)
		}
	}

	rest := `"tokens": [], "text": "", "saved": [], "recent": []`
	for _, tc := range []struct {
		name      string
		filter    string
		wantField string
	}{
		{"missing recent", fields + `, "tokens": [], "text": "", "saved": []`, "filter.recent"},
		{"extra property", fields + `, ` + rest + `, "items": []`, "filter.items"},
		{"enum field without options", `"fields": [{"id": "draft", "title": "Draft", "ops": ["="], "repeat": "no", "values": "enum"}], ` + rest, "filter.fields[0].options"},
		{"unknown operator", `"fields": [{"id": "author", "title": "Author", "ops": ["~"], "repeat": "or", "values": "suggest"}], ` + rest, "filter.fields[0].ops[0]"},
		{"unknown repeat", `"fields": [{"id": "author", "title": "Author", "ops": ["="], "repeat": "xor", "values": "suggest"}], ` + rest, "filter.fields[0].repeat"},
		{"unknown special value", `"fields": [{"id": "author", "title": "Author", "ops": ["="], "repeat": "or", "values": "suggest", "special": ["@you"]}], ` + rest, "filter.fields[0].special[0]"},
		{"option without label", `"fields": [{"id": "draft", "title": "Draft", "ops": ["="], "repeat": "no", "values": "enum", "options": [{"value": "yes"}]}], ` + rest, "filter.fields[0].options[0].label"},
		{"token with empty value", fields + `, "tokens": [{"field": "author", "op": "=", "value": ""}], "text": "", "saved": [], "recent": []`, "filter.tokens[0].value"},
		{"token of an undeclared field", fields + `, "tokens": [{"field": "reviewer", "op": "=", "value": "@me"}], "text": "", "saved": [], "recent": []`, "filter.tokens[0].field"},
		{"token with an operator the field lacks", fields + `, "tokens": [{"field": "draft", "op": "!=", "value": "yes"}], "text": "", "saved": [], "recent": []`, "filter.tokens[0].op"},
		{"saved token of an undeclared field", fields + `, "tokens": [], "text": "", "saved": [{"id": "f_1", "title": "X", "tokens": [{"field": "label", "op": "=", "value": "bug"}]}], "recent": []`, "filter.saved[0].tokens[0].field"},
		{"recent token of an undeclared field", fields + `, "tokens": [], "text": "", "saved": [], "recent": [{"tokens": [{"field": "label", "op": "=", "value": "bug"}], "text": ""}]`, "filter.recent[0].tokens[0].field"},
		{"duplicate field", `"fields": [{"id": "author", "title": "Author", "ops": ["="], "repeat": "or", "values": "suggest"}, {"id": "author", "title": "Author", "ops": ["="], "repeat": "or", "values": "suggest"}], ` + rest, "filter.fields[1].id"},
		{"duplicate saved id", fields + `, "tokens": [], "text": "", "saved": [{"id": "mine", "title": "Mine", "builtin": true}, {"id": "mine", "title": "Again"}], "recent": []`, "filter.saved[1].id"},
		{"two active", fields + `, "tokens": [], "text": "", "saved": [{"id": "mine", "title": "Mine", "builtin": true, "active": true}, {"id": "f_1", "title": "Bugs", "active": true}], "recent": []`, "filter.saved[1].active"},
		{"built-in after a saved one", fields + `, "tokens": [], "text": "", "saved": [{"id": "f_1", "title": "Bugs"}, {"id": "mine", "title": "Mine", "builtin": true}], "recent": []`, "filter.saved[1].builtin"},
		{"saved without title", fields + `, "tokens": [], "text": "", "saved": [{"id": "f_1", "title": ""}], "recent": []`, "filter.saved[0].title"},
		{"more than ten recent", fields + `, "tokens": [], "text": "", "saved": [], "recent": [` + strings.TrimSuffix(strings.Repeat(`{"tokens": [], "text": "q"},`, 11), ",") + `]`, "filter.recent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateView(KindList, []byte(withFilter(KindList, tc.filter)))
			if err == nil || !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("ValidateView = %v, want an error naming %q", err, tc.wantField)
			}
		})
	}
}

func TestParseManifestFilterValues(t *testing.T) {
	const head = `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},`
	m, err := ParseManifest([]byte(head + `"views":[
		{"id":"prs","title":"PRs","kind":"list","tool":"view_prs","tab":true,"filterValues":"filter_values"},
		{"id":"board","title":"Board","kind":"board","tool":"view_board","tab":true,"filterValues":"filter_values"},
		{"id":"runs","title":"Runs","kind":"list","tool":"view_runs","tab":true}
	]}`))
	if err != nil {
		t.Fatalf("one filter values tool shared by a list and a board: %v", err)
	}
	if got := m.FilterValuesTools(); !slices.Equal(got, []string{"filter_values"}) {
		t.Fatalf("FilterValuesTools = %v", got)
	}
	if v, _ := m.ViewByID("prs"); v.FilterValues != "filter_values" {
		t.Fatalf("view prs filterValues = %q", v.FilterValues)
	}

	for _, tc := range []struct {
		name string
		rest string
	}{
		{"on a card view", `"views":[{"id":"v","kind":"card","tool":"view_v","filterValues":"filter_values"}]}`},
		{"same tool as the view", `"views":[{"id":"v","kind":"list","tool":"view_v","filterValues":"view_v"}]}`},
		{"same tool as the chip", `"chip":{"tool":"view_chip"},"views":[{"id":"v","kind":"list","tool":"view_v","filterValues":"view_chip"}]}`},
		{"same tool as an action", `"views":[{"id":"v","kind":"board","tool":"view_v","filterValues":"save_filter"}],"actions":[{"tool":"save_filter","title":"Save filter","changes":true}]}`},
		{"not a tool name", `"views":[{"id":"v","kind":"list","tool":"view_v","filterValues":"filter values"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(head + tc.rest))
			if err == nil || !strings.Contains(err.Error(), "views[0].filterValues") {
				t.Fatalf("ParseManifest = %v, want an error naming views[0].filterValues", err)
			}
		})
	}
}

func TestReconcileFilterValuesTools(t *testing.T) {
	manifest := &Manifest{
		APIVersion: 1,
		ID:         "demo",
		Name:       "Demo",
		Version:    "0.1.0",
		Server:     ServerSpec{Command: []string{"bin/server"}},
		Views: []ViewSpec{
			{ID: "prs", Kind: KindList, Tool: "view_prs", FilterValues: "filter_values"},
			{ID: "runs", Kind: KindList, Tool: "view_runs", FilterValues: "filter_values"},
		},
	}
	readOnly := &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}
	views := []MCPTool{{Name: "view_prs", Annotations: readOnly}, {Name: "view_runs", Annotations: readOnly}}
	if err := ReconcileTools(manifest, append(slices.Clone(views), MCPTool{Name: "filter_values", Annotations: readOnly})); err != nil {
		t.Fatalf("a filter values tool shared by two views: %v", err)
	}
	err := ReconcileTools(manifest, views)
	if err == nil || !strings.Contains(err.Error(), `filter values tool "filter_values" is missing`) {
		t.Fatalf("missing filter values tool = %v", err)
	}
	if strings.Count(err.Error(), "filter_values") != 1 {
		t.Fatalf("a tool shared by two views is reported once: %v", err)
	}
	err = ReconcileTools(manifest, append(slices.Clone(views), MCPTool{Name: "filter_values"}))
	if err == nil || !strings.Contains(err.Error(), `filter values tool "filter_values" must set annotations.readOnlyHint`) {
		t.Fatalf("filter values tool without readOnlyHint = %v", err)
	}
}
