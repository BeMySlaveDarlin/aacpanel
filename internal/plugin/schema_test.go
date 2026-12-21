package plugin

import (
	"strings"
	"testing"
)

func TestAllEmbeddedSchemasCompile(t *testing.T) {
	set, err := loadSchemas()
	if err != nil {
		t.Fatalf("loadSchemas: %v", err)
	}
	if set.manifest == nil || set.events == nil || set.options == nil || set.needs == nil || len(set.views) != 7 {
		t.Fatalf("incomplete compiled schema set: views=%d", len(set.views))
	}
	if len(SchemaNames()) != 12 {
		t.Fatalf("SchemaNames() = %d, want 12", len(SchemaNames()))
	}
	for _, name := range SchemaNames() {
		raw, err := SchemaBytes(name)
		if err != nil || len(raw) == 0 {
			t.Errorf("SchemaBytes(%q): len=%d err=%v", name, len(raw), err)
		}
	}
}

func TestValidateViewsAndEvents(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		raw       string
		wantField string
	}{
		{
			name: "list valid",
			kind: KindList,
			raw:  `{"title":"PRs","items":[{"id":"42","title":"Fix bug","subtitle":"repo","badges":[{"label":"CI","tone":"bad","icon":"ci"}],"url":"https://example.com/pr/42","actions":[{"tool":"rerun_ci","args":{"id":42}}],"relations":{"branch":"fix/bug","externalKey":"LMS-42"}}]}`,
		},
		{
			name:      "list invalid badge tone",
			kind:      KindList,
			raw:       `{"items":[{"id":"1","title":"Row","badges":[{"label":"CI","tone":"purple"}]}]}`,
			wantField: "items[0].badges[0].tone",
		},
		{
			name: "card valid with threads",
			kind: KindCard,
			raw: `{
				"title": "PR #42",
				"fields": [{"label": "Author", "value": "dev"}],
				"markdown": "Summary text",
				"links": [{"title": "Open run", "view": "run", "args": {"id": 9}}],
				"threads": [{
					"id": "t1",
					"author": "reviewer",
					"at": "2026-12-19T10:00:00Z",
					"body": "Use monotonic clock",
					"file": "pkg/clock.go",
					"line": 12,
					"snippet": [{"line": 12, "kind": "add", "text": "delta := clock.Since(t)"}],
					"resolved": false,
					"replies": [{"author": "author", "at": "2026-12-19T10:05:00Z", "body": "Done"}],
					"replyAction": {"tool": "reply_thread", "args": {"thread": "t1"}}
				}]
			}`,
		},
		{
			name:      "card invalid thread missing author",
			kind:      KindCard,
			raw:       `{"title":"PR #42","threads":[{"id":"t1","at":"now","body":"note"}]}`,
			wantField: "threads[0].author",
		},
		{
			name: "board valid with move",
			kind: KindBoard,
			raw: `{
				"title": "Sprint 4",
				"move": {"tool": "move_issue", "cardArg": "issue", "columnArg": "status"},
				"columns": [{
					"id": "todo",
					"title": "To Do",
					"tone": "idle",
					"cards": [{"id": "1", "key": "LMS-1", "title": "Export CSV", "assignee": "dev", "relations": {"externalKey": "LMS-1"}}]
				}]
			}`,
		},
		{
			name: "board valid with filters",
			kind: KindBoard,
			raw: `{
				"title": "Sprint 4",
				"filters": {
					"items": [
						{"id": "all", "title": "All", "active": false, "args": {"filter": "all"}},
						{
							"id": "f_3k9a",
							"title": "In progress",
							"active": true,
							"args": {"filter": "f_3k9a"},
							"edit": {"tool": "save_filter", "group": "lifecycle", "args": {"id": "f_3k9a", "name": "In progress", "columns": ["todo"], "assignees": ["me"], "stickers": [], "hideCompleted": true, "deadline": "any", "text": ""}},
							"delete": {"tool": "delete_filter", "group": "lifecycle", "args": {"id": "f_3k9a"}}
						}
					],
					"save": {"tool": "save_filter", "group": "lifecycle", "args": {"columns": ["todo"], "assignees": ["me"], "stickers": [], "hideCompleted": true, "deadline": "any", "text": ""}}
				},
				"columns": []
			}`,
		},
		{
			name:      "board invalid move missing tool",
			kind:      KindBoard,
			raw:       `{"move":{"cardArg":"id"},"columns":[]}`,
			wantField: "move.tool",
		},
		{
			name:      "board invalid filters extra property",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[],"extra":true},"columns":[]}`,
			wantField: "filters.extra",
		},
		{
			name:      "board invalid filters item extra property",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[{"id":"all","title":"All","extra":1}]},"columns":[]}`,
			wantField: "filters.items[0].extra",
		},
		{
			name:      "board invalid filters item empty id",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[{"id":"","title":"All"}]},"columns":[]}`,
			wantField: "filters.items[0].id",
		},
		{
			name:      "board invalid filters item empty title",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[{"id":"all","title":""}]},"columns":[]}`,
			wantField: "filters.items[0].title",
		},
		{
			name:      "board invalid filters two active",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[{"id":"all","title":"All","active":true},{"id":"f_1","title":"Mine","active":true}]},"columns":[]}`,
			wantField: "filters.items[1].active",
		},
		{
			name:      "board invalid filters duplicate id",
			kind:      KindBoard,
			raw:       `{"filters":{"items":[{"id":"f_1","title":"One"},{"id":"f_1","title":"Two"}]},"columns":[]}`,
			wantField: "filters.items[1].id",
		},
		{
			name: "pipeline valid",
			kind: KindPipeline,
			raw: `{
				"title": "CI #98",
				"status": "bad",
				"stages": ["build", "test"],
				"jobs": [
					{"id": "build", "name": "build", "stage": "build", "status": "ok", "duration": "30s", "needs": [], "steps": [{"name": "go build", "status": "ok", "duration": "20s"}]},
					{"id": "test", "name": "test", "stage": "test", "status": "bad", "needs": ["build"], "logUrl": "https://example.com/log"}
				]
			}`,
		},
		{
			name:      "pipeline invalid job status",
			kind:      KindPipeline,
			raw:       `{"title":"CI","status":"ok","jobs":[{"id":"j1","name":"build","status":"exploding"}]}`,
			wantField: "jobs[0].status",
		},
		{
			name: "tiles valid",
			kind: KindTiles,
			raw:  `{"tiles":[{"label":"api-1","value":"24%","tone":"ok","hint":"healthy"}]}`,
		},
		{
			name:      "tiles missing value",
			kind:      KindTiles,
			raw:       `{"tiles":[{"label":"api-1"}]}`,
			wantField: "tiles[0].value",
		},
		{
			name: "toggle valid two items",
			kind: KindToggle,
			raw: `{
				"title": "Network",
				"items": [
					{"id": "vpn", "label": "VPN", "state": "on", "hint": "Connected", "on": {"tool": "vpn_up"}, "off": {"tool": "vpn_down"}},
					{"id": "teleport", "label": "Teleport", "state": "off", "on": {"tool": "tp_login"}, "off": {"tool": "tp_logout"}}
				]
			}`,
		},
		{
			name:      "toggle invalid item state",
			kind:      KindToggle,
			raw:       `{"items":[{"id":"vpn","label":"VPN","state":"on","on":{"tool":"vpn_up"},"off":{"tool":"vpn_down"}},{"id":"tp","label":"Teleport","state":"maybe","on":{"tool":"tp_up"},"off":{"tool":"tp_down"}}]}`,
			wantField: "items[1].state",
		},
		{
			name:      "toggle missing item off action",
			kind:      KindToggle,
			raw:       `{"items":[{"id":"vpn","label":"VPN","state":"on","on":{"tool":"vpn_up"}}]}`,
			wantField: "items[0].off",
		},
		{
			name:      "toggle rejects legacy single object",
			kind:      KindToggle,
			raw:       `{"state":"on","label":"VPN","on":{"tool":"vpn_up"},"off":{"tool":"vpn_down"}}`,
			wantField: "items",
		},
		{
			name: "chip valid",
			kind: KindChip,
			raw:  `{"tone":"bad","segments":[{"icon":"pr","value":"5","tone":"idle","view":"prs"},{"icon":"ci","value":"2","tone":"bad","view":"runs"}]}`,
		},
		{
			name:      "chip too many segments",
			kind:      KindChip,
			raw:       `{"segments":[{"value":"1"},{"value":"2"},{"value":"3"},{"value":"4"}]}`,
			wantField: "segments",
		},
		{
			name:      "chip missing value",
			kind:      KindChip,
			raw:       `{"segments":[{"icon":"pr"}]}`,
			wantField: "segments[0].value",
		},
		{
			name: "events valid",
			kind: KindEvents,
			raw:  `{"cursor":"c1","events":[{"event":"ci_failed","key":"run-98","title":"CI failed","body":"test-auth","url":"https://example.com/run/98","relations":{"branch":"feat/auth","externalKey":"LMS-9"}}]}`,
		},
		{
			name:      "events missing key",
			kind:      KindEvents,
			raw:       `{"events":[{"event":"ci_failed","title":"CI failed"}]}`,
			wantField: "events[0].key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.kind == KindEvents {
				err = ValidateEvents([]byte(tc.raw))
			} else {
				err = ValidateView(tc.kind, []byte(tc.raw))
			}
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("expected valid payload, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not mention field %q", err.Error(), tc.wantField)
			}
		})
	}
}

func TestValidateViewRejectsUnknownKind(t *testing.T) {
	if err := ValidateView("unknown", []byte(`{}`)); err == nil {
		t.Fatal("expected error for unknown kind")
	}
}

func TestValidateActionGroup(t *testing.T) {
	validGroups := []string{"review", "ci", "lifecycle", "conversation"}
	for _, g := range validGroups {
		cardRaw := `{"title":"PR #1","actions":[{"tool":"do_it","group":"` + g + `"}]}`
		if err := ValidateView(KindCard, []byte(cardRaw)); err != nil {
			t.Errorf("card action group %q rejected: %v", g, err)
		}
		listRaw := `{"items":[{"id":"1","title":"Row","actions":[{"tool":"do_it","group":"` + g + `"}]}]}`
		if err := ValidateView(KindList, []byte(listRaw)); err != nil {
			t.Errorf("list item action group %q rejected: %v", g, err)
		}
	}

	if err := ValidateView(KindCard, []byte(`{"title":"PR #1","actions":[{"tool":"do_it"}]}`)); err != nil {
		t.Errorf("card action without group rejected: %v", err)
	}
	if err := ValidateView(KindList, []byte(`{"items":[{"id":"1","title":"Row","actions":[{"tool":"do_it"}]}]}`)); err != nil {
		t.Errorf("list item action without group rejected: %v", err)
	}
	if err := ValidateView(KindPipeline, []byte(`{"title":"CI","status":"bad","jobs":[],"actions":[{"tool":"retry","group":"ci"}]}`)); err != nil {
		t.Errorf("pipeline action group ci rejected: %v", err)
	}

	invalidCases := []struct {
		name      string
		kind      string
		raw       string
		wantField string
	}{
		{
			name:      "card unknown group",
			kind:      KindCard,
			raw:       `{"title":"PR #1","actions":[{"tool":"do_it","group":"bogus"}]}`,
			wantField: "actions[0].group",
		},
		{
			name:      "card empty group",
			kind:      KindCard,
			raw:       `{"title":"PR #1","actions":[{"tool":"do_it","group":""}]}`,
			wantField: "actions[0].group",
		},
		{
			name:      "list item unknown group",
			kind:      KindList,
			raw:       `{"items":[{"id":"1","title":"Row","actions":[{"tool":"do_it","group":"bogus"}]}]}`,
			wantField: "items[0].actions[0].group",
		},
		{
			name:      "pipeline unknown group",
			kind:      KindPipeline,
			raw:       `{"title":"CI","status":"bad","jobs":[],"actions":[{"tool":"retry","group":"bogus"}]}`,
			wantField: "actions[0].group",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateView(tc.kind, []byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantField)
			}
		})
	}
}

func TestValidateOptions(t *testing.T) {
	var overLimit strings.Builder
	overLimit.WriteString(`{"options":[`)
	for i := range 1001 {
		if i > 0 {
			overLimit.WriteByte(',')
		}
		overLimit.WriteString(`{"value":"v`)
		overLimit.WriteString(itoaForTest(i))
		overLimit.WriteString(`","label":"Label"}`)
	}
	overLimit.WriteString(`]}`)

	cases := []struct {
		name      string
		raw       string
		wantField string
	}{
		{
			name: "valid with all fields",
			raw:  `{"note":"Showing accessible repos","options":[{"value":"org/a","label":"org/a","group":"org","hint":"private","suggested":true,"unavailable":false},{"value":"org/b","label":"org/b","unavailable":true,"hint":"archived"}]}`,
		},
		{
			name: "valid empty options",
			raw:  `{"options":[]}`,
		},
		{
			name:      "empty structured content",
			raw:       ``,
			wantField: "no structuredContent",
		},
		{
			name:      "missing label",
			raw:       `{"options":[{"value":"org/a"}]}`,
			wantField: "options[0].label",
		},
		{
			name:      "missing value",
			raw:       `{"options":[{"label":"Repo A"}]}`,
			wantField: "options[0].value",
		},
		{
			name:      "duplicate value",
			raw:       `{"options":[{"value":"org/a","label":"A"},{"value":"org/b","label":"B"},{"value":"org/a","label":"A dup"}]}`,
			wantField: "options[2].value",
		},
		{
			name:      "over 1000 options",
			raw:       overLimit.String(),
			wantField: "options",
		},
		{
			name:      "unexpected field",
			raw:       `{"options":[{"value":"org/a","label":"A","extra":true}]}`,
			wantField: "options[0].extra",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateOptions([]byte(tc.raw))
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("expected valid options, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantField)
			}
		})
	}
}

func TestValidateNeedsAndActionResult(t *testing.T) {
	validNeeds := `{
		"needs": {
			"title": "Resolve issue",
			"description": "Fill fields required by Jira transition",
			"inputSchema": {
				"type": "object",
				"required": ["resolution", "comment"],
				"properties": {
					"resolution": {
						"type": "string",
						"title": "Resolution",
						"oneOf": [
							{"const": "10000", "title": "Done"},
							{"const": "10001", "title": "Won't Do"}
						]
					},
					"comment": {"type": "string", "title": "Comment", "format": "multiline"},
					"estimate": {"type": "number", "title": "Estimate"},
					"note": {"type": "string", "title": "Note"}
				}
			}
		}
	}`
	cases := []struct {
		name      string
		raw       string
		wantField string
	}{
		{name: "valid needs", raw: validNeeds},
		{name: "empty raw", raw: ``, wantField: "no structuredContent"},
		{
			name:      "missing title",
			raw:       `{"needs":{"inputSchema":{"type":"object","properties":{"comment":{"type":"string"}}}}}`,
			wantField: "needs.title",
		},
		{
			name:      "empty properties",
			raw:       `{"needs":{"title":"Resolve","inputSchema":{"type":"object","properties":{}}}}`,
			wantField: "needs.inputSchema.properties",
		},
		{
			name:      "required missing from properties",
			raw:       `{"needs":{"title":"Resolve","inputSchema":{"type":"object","required":["resolution"],"properties":{"comment":{"type":"string"}}}}}`,
			wantField: "needs.inputSchema.required[0]",
		},
		{
			name:      "unknown root property",
			raw:       `{"extra":1,"needs":{"title":"Resolve","inputSchema":{"type":"object","properties":{"comment":{"type":"string"}}}}}`,
			wantField: "extra",
		},
		{
			name:      "null needs",
			raw:       `{"needs":null}`,
			wantField: "needs",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNeeds([]byte(tc.raw))
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("expected valid needs payload, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantField)
			}
		})
	}

	for _, okRaw := range []string{"", "null", `{"filter":"f1"}`, validNeeds} {
		if err := ValidateActionResult([]byte(okRaw)); err != nil {
			t.Errorf("ValidateActionResult(%s) unexpectedly failed: %v", okRaw, err)
		}
	}
	if err := ValidateActionResult([]byte(`{"needs":{}}`)); err == nil || !strings.Contains(err.Error(), "needs.") {
		t.Fatalf("ValidateActionResult malformed needs = %v, want field error", err)
	}
}

func itoaForTest(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
