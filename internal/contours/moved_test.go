package contours

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// movedCase is a case of testdata/moved.json, which the collector's python
// reads as well: how the host names a home moved into a working contour while
// the wrapper's registry names it at its old place, at the home of its
// account, under the map's name or not at all — the map calls the contour
// Office, the registry office.
type movedCase struct {
	Name       string      `json:"name"`
	Registry   [][2]string `json:"registry"`
	Contours   [][2]string `json:"contours"`
	CodexHomes [][2]string `json:"codexHomes"`
}

// movedLayout lays out a home of claude moved into contour Office of a root
// of the panel's own, its old place a link to the home of account office, a
// home of claude the host keeps beside it, and the codex homes the host lists.
func movedLayout(t *testing.T) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = filepath.Join(home, "root")
	account := filepath.Join(root, "contours", "Office", "claude", "accounts", "office")
	for _, dir := range []string{account, filepath.Join(root, "contours", "Office", "claude", "shared", "projects"),
		filepath.Join(home, ".claude"), filepath.Join(home, ".claude-kept"), filepath.Join(home, ".codex-profiles", "office")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(account, filepath.Join(home, ".claude-office")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	t.Setenv(CodexHomesEnv, filepath.Join(home, ".codex")+":"+filepath.Join(home, ".codex-profiles", "office"))
	return home, root
}

func movedCases(t *testing.T) []movedCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/moved.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []movedCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("the shared cases are empty: the test checks nothing")
	}
	return cases
}

// A home moved into a working contour is named after the working contour,
// whatever the registry calls it: the contour of each config directory the
// host lists, and the contour a codex home pairs with by it.
func TestAMovedHomeIsNamedByItsWorkingContour(t *testing.T) {
	for _, c := range movedCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			home, root := movedLayout(t)
			at := strings.NewReplacer("{home}", home, "{root}", root).Replace
			var registry strings.Builder
			for _, row := range c.Registry {
				registry.WriteString(row[0] + " | * | " + at(row[1]) + " | -\n")
			}
			accountsOf(t, home, registry.String(), filepath.Join(home, ".claude"))
			if len(c.Registry) == 0 {
				t.Setenv(RegistryEnv, "")
			}
			var got, want [][2]string
			for _, dir := range ContourDirs() {
				got = append(got, [2]string{ContourOf(dir), dir})
			}
			for _, row := range c.Contours {
				want = append(want, [2]string{row[0], at(row[1])})
			}
			if !slices.Equal(got, want) {
				t.Errorf("the contours are %q, want %q", got, want)
			}
			got, want = nil, nil
			for _, h := range listedCodexHomes() {
				got = append(got, [2]string{h.Contour, h.Dir})
			}
			for _, row := range c.CodexHomes {
				want = append(want, [2]string{row[0], at(row[1])})
			}
			if !slices.Equal(got, want) {
				t.Errorf("the codex homes are %q, want %q", got, want)
			}
		})
	}
}

// codexNames is testdata/codex-names.json, which the collector's python reads
// as well: the homes of codex after the codex home of contour Office moved
// into the home of its account office, each with the name the executor keeps
// what it holds of the home by — the queues of its threads, its limits, its
// release — and the collector reads them by.
type codexNames struct {
	Registry [][2]string `json:"registry"`
	Listed   []string    `json:"listed"`
	Homes    []struct {
		Dir     string `json:"dir"`
		Contour string `json:"contour"`
		Name    string `json:"name"`
	} `json:"homes"`
}

// The home of an account of a working contour is named by its contour and
// the account, a home the host lists by its contour alone.
func TestACodexHomeIsNamedAsTheCollectorReadsItsFiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/codex-names.json")
	if err != nil {
		t.Fatal(err)
	}
	var c codexNames
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	home, root := movedLayout(t)
	at := strings.NewReplacer("{home}", home, "{root}", root).Replace
	account := filepath.Join(root, "contours", "Office", "codex", "accounts", "office")
	old := filepath.Join(home, ".codex-profiles", "office")
	if err := os.MkdirAll(account, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(account, old); err != nil {
		t.Fatal(err)
	}
	var registry, listed []string
	for _, row := range c.Registry {
		registry = append(registry, row[0]+" | * | "+at(row[1])+" | -\n")
	}
	for _, dir := range c.Listed {
		listed = append(listed, at(dir))
	}
	accountsOf(t, home, strings.Join(registry, ""), filepath.Join(home, ".claude"))
	t.Setenv(CodexHomesEnv, strings.Join(listed, string(os.PathListSeparator)))
	var got, want [][3]string
	for _, h := range CodexHomes() {
		got = append(got, [3]string{h.Dir, h.Contour, h.Name()})
	}
	for _, h := range c.Homes {
		want = append(want, [3]string{at(h.Dir), h.Contour, h.Name})
	}
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("the codex homes are %q, want %q", got, want)
	}
}
