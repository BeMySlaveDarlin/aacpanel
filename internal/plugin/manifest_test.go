package plugin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupportsAPIVersion(t *testing.T) {
	cases := []struct {
		api, current int
		want         bool
	}{
		{0, 1, false},
		{1, 1, true},
		{2, 1, false},
		{1, 2, true},
		{2, 2, true},
		{3, 2, false},
		{0, 2, false},
		{1, 3, false},
		{2, 3, true},
		{3, 3, true},
		{4, 3, false},
		{1, 0, false},
	}
	for _, tc := range cases {
		if got := SupportsAPIVersion(tc.api, tc.current); got != tc.want {
			t.Errorf("SupportsAPIVersion(%d, %d) = %v, want %v", tc.api, tc.current, got, tc.want)
		}
	}
}

func TestParseManifestValid(t *testing.T) {
	minimal := `{
		"apiVersion": 1,
		"id": "demo",
		"name": "Demo",
		"version": "0.1.0",
		"server": { "command": ["bin/server"] }
	}`
	m, err := ParseManifest([]byte(minimal))
	if err != nil {
		t.Fatalf("minimal manifest rejected: %v", err)
	}
	if m.ID != "demo" || m.APIVersion != 1 {
		t.Fatalf("unexpected parsed manifest: %+v", m)
	}

	full := `{
		"apiVersion": 1,
		"id": "sample_vcs",
		"name": "Sample VCS",
		"version": "1.2.3-beta.1",
		"description": "Pull requests and CI runs",
		"icon": "icon.svg",
		"icons": { "pr": "icons/pr.svg", "ci": "icons/ci.svg" },
		"chip": { "tool": "view_chip", "refresh": { "everyMin": 5 } },
		"server": { "command": ["bin/server", "--stdio"] },
		"network": ["api.example.com", "uploads.example.com:443"],
		"secrets": [
			{ "id": "token", "title": "API Token", "hint": "read PR and actions", "required": true }
		],
		"settings": {
			"type": "object",
			"properties": {
				"repos": { "type": "array", "items": { "type": "string" }, "title": "Repositories" }
			}
		},
		"views": [
			{ "id": "prs", "title": "PR", "kind": "list", "tool": "view_prs", "tab": true, "open": "pr", "refresh": { "onOpen": true, "everyMin": 5 } },
			{ "id": "runs", "title": "CI/CD", "kind": "list", "tool": "view_runs", "tab": true, "open": "run", "refresh": { "onOpen": true } },
			{ "id": "pr", "kind": "card", "tool": "view_pr" },
			{ "id": "run", "kind": "pipeline", "tool": "view_run" }
		],
		"pages": [
			{ "id": "insights", "title": "Insights", "resource": "ui://sample_vcs/insights" }
		],
		"actions": [
			{ "tool": "review_pr", "title": "Review PR", "changes": true },
			{ "tool": "merge_pr", "title": "Merge PR", "changes": true, "danger": true }
		],
		"events": [
			{ "id": "ci_failed", "title": "CI failed", "push": true },
			{ "id": "pr_merged", "title": "PR merged", "push": false }
		],
		"poll": { "everyMin": 5, "tool": "poll_updates" }
	}`
	m, err = ParseManifest([]byte(full))
	if err != nil {
		t.Fatalf("full manifest rejected: %v", err)
	}
	if got := m.PollTool(); got != "poll_updates" {
		t.Errorf("PollTool() = %q, want poll_updates", got)
	}
	if _, ok := m.ViewByID("pr"); !ok {
		t.Error("expected view pr")
	}
	if !m.HasAction("merge_pr") || !m.HasEvent("ci_failed") {
		t.Error("expected declared action and event")
	}
}

func TestParseManifestInvalidNamesField(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantField string
		wantErr   error
	}{
		{
			name:      "missing id",
			raw:       `{"apiVersion":1,"name":"Demo","version":"0.1.0","server":{"command":["bin/server"]}}`,
			wantField: "id",
		},
		{
			name:      "missing server.command",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{}}`,
			wantField: "server.command",
		},
		{
			name:      "apiVersion zero",
			raw:       `{"apiVersion":0,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]}}`,
			wantField: "apiVersion",
		},
		{
			name:      "unsupported apiVersion",
			raw:       `{"apiVersion":2,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]}}`,
			wantField: "apiVersion",
			wantErr:   ErrUnsupportedAPIVersion,
		},
		{
			name:      "invalid view kind",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"v","title":"V","kind":"table","tool":"view_v"}]}`,
			wantField: "views[0].kind",
		},
		{
			name:      "tab view missing title",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"v","kind":"list","tool":"view_v","tab":true}]}`,
			wantField: "views[0].title",
		},
		{
			name:      "dangling open target",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"v","title":"V","kind":"list","tool":"view_v","open":"missing"}]}`,
			wantField: "views[0].open",
		},
		{
			name:      "danger without changes",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"actions":[{"tool":"wipe","title":"Wipe","danger":true}]}`,
			wantField: "actions[0].changes",
		},
		{
			name:      "icon traversal",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","icon":"../escape.svg","server":{"command":["bin/server"]}}`,
			wantField: "icon",
		},
		{
			name:      "command traversal",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["../bin/server"]}}`,
			wantField: "server.command[0]",
		},
		{
			name:      "invalid settings schema",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"settings":{"type":"bogus"}}`,
			wantField: "settings",
		},
		{
			name:      "unexpected root field",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"extra":true}`,
			wantField: "extra",
		},
		{
			name:      "tool collision between view and action",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"v","kind":"list","tool":"shared"}],"actions":[{"tool":"shared","title":"Shared","changes":true}]}`,
			wantField: "actions[0].tool",
		},
		{
			name:      "duplicate view id",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"v","kind":"list","tool":"t1"},{"id":"v","kind":"list","tool":"t2"}]}`,
			wantField: "views[1].id",
		},
		{
			name:      "invalid page uri",
			raw:       `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"pages":[{"id":"p","title":"P","resource":"https://example.com"}]}`,
			wantField: "pages[0].resource",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error wrapping %v, got %v", tc.wantErr, err)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not name field %q", err.Error(), tc.wantField)
			}
		})
	}
}

func TestLoadManifestChecksIconFiles(t *testing.T) {
	dir := t.TempDir()
	raw := `{
		"apiVersion": 1,
		"id": "demo",
		"name": "Demo",
		"version": "0.1.0",
		"icon": "icon.svg",
		"icons": { "pr": "icons/pr.svg" },
		"server": { "command": ["bin/server"] }
	}`
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadManifest(dir)
	if err == nil {
		t.Fatal("expected missing icon error")
	}
	if !strings.Contains(err.Error(), "icon") || !strings.Contains(err.Error(), "icons.pr") {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icon.svg"), []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "icons"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icons", "pr.svg"), []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(dir); err != nil {
		t.Fatalf("expected valid manifest after writing icons: %v", err)
	}
}

func TestParseManifestSettingsXOptions(t *testing.T) {
	validRaw := `{
		"apiVersion": 1,
		"id": "demo",
		"name": "Demo",
		"version": "0.1.0",
		"server": { "command": ["bin/server"] },
		"views": [{ "id": "items", "kind": "list", "tool": "view_items" }],
		"actions": [{ "tool": "do_thing", "title": "Do thing", "changes": true }],
		"settings": {
			"type": "object",
			"properties": {
				"repo": { "type": "string", "x-options": { "tool": "list_repos" } },
				"extraRepos": { "type": "array", "items": { "type": "string" }, "x-options": { "tool": "list_repos" } },
				"limit": { "type": "integer" }
			}
		}
	}`
	m, err := ParseManifest([]byte(validRaw))
	if err != nil {
		t.Fatalf("expected valid x-options manifest, got %v", err)
	}
	if tool, ok := m.SettingsOptionTool("repo"); !ok || tool != "list_repos" {
		t.Fatalf("SettingsOptionTool(repo) = (%q, %v)", tool, ok)
	}
	if tool, ok := m.SettingsOptionTool("extraRepos"); !ok || tool != "list_repos" {
		t.Fatalf("SettingsOptionTool(extraRepos) = (%q, %v)", tool, ok)
	}
	if _, ok := m.SettingsOptionTool("limit"); ok {
		t.Fatal("limit should not have an x-options tool")
	}
	if got := m.SettingsOptionTools(); len(got) != 1 || got[0] != "list_repos" {
		t.Fatalf("SettingsOptionTools() = %v, want [list_repos]", got)
	}
	if !m.HasSettingsOptionTool("list_repos") {
		t.Fatal("HasSettingsOptionTool(list_repos) = false")
	}
	if err := ValidateSettings(m, map[string]any{"repo": "any/unlisted", "extraRepos": []any{"foo/bar"}, "limit": 5}); err != nil {
		t.Fatalf("ValidateSettings should ignore x-options annotation: %v", err)
	}

	cases := []struct {
		name      string
		settings  string
		wantField string
	}{
		{
			name:      "number property",
			settings:  `{"type":"object","properties":{"n":{"type":"number","x-options":{"tool":"list_nums"}}}}`,
			wantField: "settings.properties.n.x-options",
		},
		{
			name:      "integer property",
			settings:  `{"type":"object","properties":{"n":{"type":"integer","x-options":{"tool":"list_nums"}}}}`,
			wantField: "settings.properties.n.x-options",
		},
		{
			name:      "boolean property",
			settings:  `{"type":"object","properties":{"flag":{"type":"boolean","x-options":{"tool":"list_flags"}}}}`,
			wantField: "settings.properties.flag.x-options",
		},
		{
			name:      "array of numbers",
			settings:  `{"type":"object","properties":{"ids":{"type":"array","items":{"type":"number"},"x-options":{"tool":"list_ids"}}}}`,
			wantField: "settings.properties.ids.x-options",
		},
		{
			name:      "empty tool name",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{"tool":""}}}}`,
			wantField: "settings.properties.repo.x-options.tool",
		},
		{
			name:      "missing tool field",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{}}}}`,
			wantField: "settings.properties.repo.x-options.tool",
		},
		{
			name:      "invalid tool name",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{"tool":"bad tool!"}}}}`,
			wantField: "settings.properties.repo.x-options.tool",
		},
		{
			name:      "extra key inside x-options",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{"tool":"list_repos","extra":true}}}}`,
			wantField: "settings.properties.repo.x-options.extra",
		},
		{
			name:      "root x-options",
			settings:  `{"type":"object","x-options":{"tool":"list_repos"},"properties":{}}`,
			wantField: "settings.x-options",
		},
		{
			name:      "collides with view tool",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{"tool":"view_items"}}}}`,
			wantField: "settings.properties.repo.x-options.tool",
		},
		{
			name:      "collides with action tool",
			settings:  `{"type":"object","properties":{"repo":{"type":"string","x-options":{"tool":"do_thing"}}}}`,
			wantField: "settings.properties.repo.x-options.tool",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"apiVersion":1,"id":"demo","name":"Demo","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"items","kind":"list","tool":"view_items"}],"actions":[{"tool":"do_thing","title":"Do thing","changes":true}],"settings":` + tc.settings + `}`
			_, err := ParseManifest([]byte(raw))
			if err == nil {
				t.Fatalf("expected error mentioning %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantField)
			}
		})
	}
}

func TestParseManifestXNetworkAndOptionSecrets(t *testing.T) {
	validRaw := `{
		"apiVersion": 1,
		"id": "gitlab",
		"name": "GitLab",
		"version": "0.1.0",
		"server": { "command": ["bin/server"] },
		"views": [{ "id": "items", "kind": "list", "tool": "view_items" }],
		"settings": {
			"type": "object",
			"properties": {
				"baseUrl": {
					"type": "string",
					"format": "uri",
					"title": "GitLab URL",
					"x-network": true,
					"x-options": { "tool": "list_hosts", "secrets": false }
				},
				"mirrorUrl": {
					"type": "string",
					"x-network": true
				},
				"repo": {
					"type": "string",
					"x-options": { "tool": "list_repos" }
				},
				"group": {
					"type": "string",
					"x-options": { "tool": "list_groups", "secrets": true }
				}
			}
		}
	}`
	m, err := ParseManifest([]byte(validRaw))
	if err != nil {
		t.Fatalf("expected valid x-network manifest, got %v", err)
	}
	if spec, ok := m.SettingsOption("baseUrl"); !ok || spec.Tool != "list_hosts" || spec.Secrets {
		t.Fatalf("SettingsOption(baseUrl) = (%+v, %v), want tool=list_hosts secrets=false", spec, ok)
	}
	if spec, ok := m.SettingsOption("repo"); !ok || spec.Tool != "list_repos" || !spec.Secrets {
		t.Fatalf("SettingsOption(repo) = (%+v, %v), want secrets=true default", spec, ok)
	}
	if spec, ok := m.SettingsOption("group"); !ok || !spec.Secrets {
		t.Fatalf("SettingsOption(group) = (%+v, %v), want secrets=true", spec, ok)
	}
	if !m.ToolAllowsMissingSecrets("list_hosts") || m.ToolAllowsMissingSecrets("list_repos") || m.ToolAllowsMissingSecrets("list_groups") {
		t.Fatal("ToolAllowsMissingSecrets mismatch")
	}
	fields := m.NetworkSettingFields()
	if len(fields) != 2 || fields[0] != (NetworkSettingField{Field: "baseUrl", Title: "GitLab URL"}) || fields[1] != (NetworkSettingField{Field: "mirrorUrl", Title: "mirrorUrl"}) {
		t.Fatalf("NetworkSettingFields() = %+v", fields)
	}
	hosts := m.NetworkSettingHosts(map[string]any{
		"baseUrl":   "https://GitLab.Example.Local:8443/api/v4",
		"mirrorUrl": "",
	})
	if len(hosts) != 1 || hosts[0] != (NetworkSettingHost{Field: "baseUrl", Host: "gitlab.example.local:8443"}) {
		t.Fatalf("NetworkSettingHosts() = %+v", hosts)
	}

	// Reject invalid x-network and x-options.secrets declarations.
	badManifests := []struct {
		name      string
		settings  string
		wantField string
	}{
		{
			name:      "x-network on array",
			settings:  `{"type":"object","properties":{"urls":{"type":"array","items":{"type":"string"},"x-network":true}}}`,
			wantField: "settings.properties.urls.x-network",
		},
		{
			name:      "x-network on number",
			settings:  `{"type":"object","properties":{"port":{"type":"number","x-network":true}}}`,
			wantField: "settings.properties.port.x-network",
		},
		{
			name:      "x-network on integer",
			settings:  `{"type":"object","properties":{"port":{"type":"integer","x-network":true}}}`,
			wantField: "settings.properties.port.x-network",
		},
		{
			name:      "x-network on boolean",
			settings:  `{"type":"object","properties":{"flag":{"type":"boolean","x-network":true}}}`,
			wantField: "settings.properties.flag.x-network",
		},
		{
			name:      "x-network non-bool value",
			settings:  `{"type":"object","properties":{"baseUrl":{"type":"string","x-network":"yes"}}}`,
			wantField: "settings.properties.baseUrl.x-network",
		},
		{
			name:      "root x-network",
			settings:  `{"type":"object","x-network":true,"properties":{}}`,
			wantField: "settings.x-network",
		},
		{
			name:      "x-options.secrets non-bool",
			settings:  `{"type":"object","properties":{"baseUrl":{"type":"string","x-options":{"tool":"list_hosts","secrets":"no"}}}}`,
			wantField: "settings.properties.baseUrl.x-options.secrets",
		},
	}
	for _, tc := range badManifests {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"apiVersion":1,"id":"gitlab","name":"GitLab","version":"0.1.0","server":{"command":["bin/server"]},"settings":` + tc.settings + `}`
			_, err := ParseManifest([]byte(raw))
			if err == nil || !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("expected error naming %q, got %v", tc.wantField, err)
			}
		})
	}

	// ValidateNetworkURL and ValidateSettings reject junk URLs and accept valid http(s) URLs.
	for _, bad := range []string{"not-a-url", "ftp://gitlab.local", "https://", "https://user:pass@gitlab.local", "https://bad host", "https://gitlab.local:99999"} {
		if _, err := ValidateNetworkURL(bad); err == nil {
			t.Errorf("ValidateNetworkURL(%q) unexpectedly passed", bad)
		}
		if err := ValidateSettings(m, map[string]any{"baseUrl": bad}); err == nil || !strings.Contains(err.Error(), "baseUrl") {
			t.Errorf("ValidateSettings(%q) = %v, want error naming baseUrl", bad, err)
		}
	}
	for _, good := range []string{"https://gitlab.example.local", "http://10.0.0.5:8080/sub", ""} {
		if err := ValidateSettings(m, map[string]any{"baseUrl": good}); err != nil {
			t.Errorf("ValidateSettings(%q) unexpectedly failed: %v", good, err)
		}
	}
}
