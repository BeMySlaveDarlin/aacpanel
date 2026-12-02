package contours

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// layoutCase is a case of testdata/accounts.json, which the collector's
// python reads as well: the one rule of the homes of accounts, in two languages.
type layoutCase struct {
	Name      string            `json:"name"`
	Marker    *string           `json:"marker"`
	Dirs      []string          `json:"dirs"`
	Files     []string          `json:"files"`
	Links     map[string]string `json:"links"`
	Homes     []string          `json:"homes"`
	ContourOf map[string]string `json:"contourOf"`
	// CodexHomes are the homes of codex's accounts as contour, account and
	// path; CodexContourOf the contour of a codex home by its path.
	CodexHomes     [][3]string       `json:"codexHomes"`
	CodexContourOf map[string]string `json:"codexContourOf"`
}

// laidOut puts the tree of a case under a root of the panel's and points the
// environment at it, with the personal contour alone listed.
func laidOut(t *testing.T, c layoutCase) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = filepath.Join(home, "root")
	accountsOf(t, home, "")
	t.Setenv("AACP_ROOT", root)
	for _, dir := range c.Dirs {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range c.Files {
		if err := os.WriteFile(filepath.Join(root, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range c.Links {
		if err := os.Symlink(filepath.Join(root, to), filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	if c.Marker != nil {
		if err := os.WriteFile(filepath.Join(root, "layout"), []byte(*c.Marker), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, root
}

// The home of every claude account of a working contour is a config
// directory of the host, after the contours it lists, by contour and
// account, as the disk has it; shared/ and detached/, codex's accounts and
// what is no plain directory are not. A path under contours/<contour>/ is
// that contour's. Without the marker of the root nothing changes.
func TestTheHomesOfAccountsAreConfigDirectories(t *testing.T) {
	raw, err := os.ReadFile("testdata/accounts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []layoutCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home, root := laidOut(t, c)
			listed := []string{filepath.Join(home, ".claude")}
			want := slices.Clone(listed)
			for _, h := range c.Homes {
				want = append(want, filepath.Join(root, h))
			}
			if got := ConfigDirs(); !slices.Equal(got, want) {
				t.Errorf("the config directories:\n got %v\n want %v", got, want)
			}
			if got := ContourDirs(); !slices.Equal(got, listed) {
				t.Errorf("the listed contours took the homes of accounts in: %v", got)
			}
			for rel, contour := range c.ContourOf {
				if got := ContourOf(filepath.Join(root, rel)); got != contour {
					t.Errorf("the contour of %s is %q, want %q", rel, got, contour)
				}
			}
		})
	}
}

// The home of every codex account of a working contour is a codex home of the
// host, after the homes it lists, by contour and account, under the contour
// its path lies in; shared/ and detached/, claude's accounts and what is no
// plain directory are not. Without the marker of the root nothing changes.
func TestTheHomesOfCodexAccountsAreCodexHomes(t *testing.T) {
	raw, err := os.ReadFile("testdata/accounts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []layoutCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home, root := laidOut(t, c)
			t.Setenv(CodexHomesEnv, "")
			listed := []CodexHome{{Dir: filepath.Join(home, ".codex"), Contour: Personal}}
			want := slices.Clone(listed)
			for _, h := range c.CodexHomes {
				want = append(want, CodexHome{Contour: h[0], Account: h[1], Dir: filepath.Join(root, h[2])})
			}
			if got := CodexHomes(); !slices.Equal(got, want) {
				t.Errorf("the codex homes:\n got %+v\n want %+v", got, want)
			}
			if got := listedCodexHomes(); !slices.Equal(got, listed) {
				t.Errorf("the listed homes took the homes of accounts in: %+v", got)
			}
			for rel, contour := range c.CodexContourOf {
				if got := CodexContour(filepath.Join(root, rel)); got != contour {
					t.Errorf("the contour of %s is %q, want %q", rel, got, contour)
				}
			}
		})
	}
}

// The home of an account is said by its contour and its account, a home the
// host lists by its contour alone.
func TestACodexHomeIsNamedByItsContourAndAccount(t *testing.T) {
	if got := (CodexHome{Contour: "work", Account: "one"}).Name(); got != "work/one" {
		t.Errorf("the home of an account is named %q", got)
	}
	if got := (CodexHome{Contour: "work"}).Name(); got != "work" {
		t.Errorf("a listed home is named %q", got)
	}
}

// A contour with codex accounts and no codex home the host lists has none for
// a project bound to no account: the home of an account is not picked for it.
func TestAContourHasNoCodexHomeOfItsAccounts(t *testing.T) {
	marker := "1"
	home, _ := laidOut(t, layoutCase{Marker: &marker, Dirs: []string{"contours/work/codex/accounts/one"}})
	work := filepath.Join(home, ".claude-work")
	accountsOf(t, home, "work | /srv/work/ | "+work+" | -\n", filepath.Join(home, ".claude"))
	t.Setenv(CodexHomesEnv, filepath.Join(home, ".codex"))
	if ContourOf(work) != "work" || len(CodexHomes()) != 2 {
		t.Fatalf("the scene is not contour work with an account: %q, %+v", ContourOf(work), CodexHomes())
	}
	if got, ok := CodexHomeOf(work); ok {
		t.Errorf("contour work starts codex in %+v", got)
	}
}

// A home of an account named like a contour of the map takes no codex home
// away from the contour of the registry it pairs with: ~/.codex-profiles/work
// stays with the account of ~/.claude-work beside an account home of work.
func TestTheHomesOfAccountsLeaveTheCodexHomesPaired(t *testing.T) {
	marker := "1"
	home, _ := laidOut(t, layoutCase{Marker: &marker, Dirs: []string{"contours/work/claude/accounts/one"}})
	work := filepath.Join(home, ".claude-work")
	accountsOf(t, home, "", filepath.Join(home, ".claude"), work)
	codex := filepath.Join(home, ".codex-profiles", "work")
	t.Setenv(CodexHomesEnv, codex)

	if got := CodexHomes(); len(got) != 1 || got[0].Contour != "claude-work" {
		t.Errorf("the codex home of the map's name pairs as %+v, not with claude-work", got)
	}
	if got, ok := CodexHomeOf(work); !ok || got.Dir != codex {
		t.Errorf("the codex home of %s is %+v (%v)", work, got, ok)
	}
}
