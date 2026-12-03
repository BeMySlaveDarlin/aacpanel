package contours

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// agentsCase is a case of testdata/agents.json, which the collector's python
// reads as well: the agents a value of AgentsEnv serves, in two languages.
type agentsCase struct {
	Name   string   `json:"name"`
	Agents *string  `json:"agents"`
	Serves []string `json:"serves"`
}

// The agents the install chose are the only ones whose contours and homes
// the host lists: an agent left out of AACP_AGENTS has none, the default
// ~/.claude and ~/.codex included, and the homes of its accounts in a
// working contour are not listed either. No key is an install made before the
// choice, and every agent stands as it did. A codex home with claude left out
// pairs with no claude account and stands under its own name, the one the
// installer gives its contour on the map.
func TestOnlyTheAgentsChosenHaveContoursAndHomes(t *testing.T) {
	raw, err := os.ReadFile("testdata/agents.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []agentsCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(home, "root")
			personal, work := filepath.Join(home, ".claude"), filepath.Join(home, ".claude-work")
			accountsOf(t, home, "", personal, work)
			listed := []string{filepath.Join(home, ".codex"), filepath.Join(home, ".codex-profiles", "work")}
			t.Setenv(CodexHomesEnv, strings.Join(listed, string(os.PathListSeparator)))
			t.Setenv("AACP_ROOT", root)
			claudeHome := filepath.Join(root, "contours", "team", "claude", "accounts", "one")
			codexHome := filepath.Join(root, "contours", "team", "codex", "accounts", "c1")
			agyHome := filepath.Join(root, "contours", "team", "agy", "accounts", "g1")
			for _, dir := range []string{claudeHome, codexHome, agyHome} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(AgentsEnv, "")
			if c.Agents == nil {
				os.Unsetenv(AgentsEnv)
			} else {
				t.Setenv(AgentsEnv, *c.Agents)
			}

			for _, agent := range []string{"claude", "codex", "agy"} {
				if got, want := Serves(agent), slices.Contains(c.Serves, agent); got != want {
					t.Errorf("Serves(%q) is %v, want %v", agent, got, want)
				}
			}

			var contours, configs []string
			var loaded []Contour
			var claudeAccounts []AccountHome
			if slices.Contains(c.Serves, "claude") {
				contours = []string{personal, work}
				configs = []string{personal, work, claudeHome}
				loaded = []Contour{{Profile: Personal, Prefix: "*", Config: personal}}
				claudeAccounts = []AccountHome{{Contour: "team", Account: "one", Dir: claudeHome}}
			}
			if got := ContourDirs(); !slices.Equal(got, contours) {
				t.Errorf("the claude contours are %v, want %v", got, contours)
			}
			if got := ConfigDirs(); !slices.Equal(got, configs) {
				t.Errorf("the claude config directories are %v, want %v", got, configs)
			}
			if got := Load(); !slices.Equal(got, loaded) {
				t.Errorf("the contours loaded are %+v, want %+v", got, loaded)
			}
			if got := AccountHomes("claude"); !slices.Equal(got, claudeAccounts) {
				t.Errorf("the homes of claude's accounts are %+v, want %+v", got, claudeAccounts)
			}

			var homes []CodexHome
			var codexAccounts []AccountHome
			if slices.Contains(c.Serves, "codex") {
				paired := "work"
				if slices.Contains(c.Serves, "claude") {
					paired = "claude-work"
				}
				homes = []CodexHome{{Dir: listed[0], Contour: Personal}, {Dir: listed[1], Contour: paired},
					{Dir: codexHome, Contour: "team", Account: "c1"}}
				codexAccounts = []AccountHome{{Contour: "team", Account: "c1", Dir: codexHome}}
			}
			if got := CodexHomes(); !slices.Equal(got, homes) {
				t.Errorf("the codex homes are %+v, want %+v", got, homes)
			}
			if got := AccountHomes("codex"); !slices.Equal(got, codexAccounts) {
				t.Errorf("the homes of codex's accounts are %+v, want %+v", got, codexAccounts)
			}
			if got, ok := CodexHomeOf(personal); ok != slices.Contains(c.Serves, "codex") ||
				(ok && got.Dir != listed[0]) {
				t.Errorf("the codex home of the personal contour is %+v (%v)", got, ok)
			}
			var agyAccounts []AccountHome
			if slices.Contains(c.Serves, "agy") {
				agyAccounts = []AccountHome{{Contour: "team", Account: "g1", Dir: agyHome}}
			}
			if got := AccountHomes("agy"); !slices.Equal(got, agyAccounts) {
				t.Errorf("the homes of agy's accounts are %+v, want %+v", got, agyAccounts)
			}
		})
	}
}
