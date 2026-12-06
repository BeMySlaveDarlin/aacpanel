package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"aacpanel/internal/sessionfile"
)

// A place is named by its key: the home of an account of a working contour
// by the shared/ of its agent, and every other config directory by itself,
// so the files kept of a session not on an account keep their names to the
// byte. The collector reads the same cases (agent/sessionfile.py).
func TestAPlaceOfAnAccountIsKeyedByItsContour(t *testing.T) {
	raw, err := os.ReadFile("testdata/places.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, ConfigDir, Key, File string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got, ok := Place{ConfigDir: c.ConfigDir, Dir: "/srv/proj/lab"}.Clean()
		if !ok || got.ConfigDir != c.Key {
			t.Errorf("%s: %s is keyed by %q (%v), want %q", c.Name, c.ConfigDir, got.ConfigDir, ok, c.Key)
		}
		if file := sessionfile.Name(got.ConfigDir, got.Dir, "lead"); file != c.File {
			t.Errorf("%s: the file of a session is %s, want %s", c.Name, file, c.File)
		}
	}
}

// The old place of a home moved into a working contour is a link to the home
// of the contour's first account, and a session started there — by a wrapper,
// or woken on the directory it slept on — is keyed as the sessions of the
// account are: by shared/. A link that leads anywhere else keeps its own
// name, as does a directory.
func TestTheOldPlaceOfAMovedHomeIsKeyedByItsContour(t *testing.T) {
	tmp := t.TempDir()
	agent := filepath.Join(tmp, "root", "contours", "Office", "claude")
	home := filepath.Join(agent, "accounts", "office")
	elsewhere := filepath.Join(tmp, "elsewhere")
	for _, d := range []string{home, elsewhere, filepath.Join(agent, "shared")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := filepath.Join(tmp, ".claude-office")
	relative := filepath.Join(tmp, ".claude-near")
	other := filepath.Join(tmp, ".claude-other")
	for link, to := range map[string]string{old: home, relative: "root/contours/Office/claude/accounts/office", other: elsewhere} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	shared := filepath.Join(agent, "shared")
	for dir, want := range map[string]string{old: shared, old + "/": shared, relative: shared, home: shared,
		other: other, elsewhere: elsewhere} {
		got, ok := Place{ConfigDir: dir, Dir: "/srv/proj/lab"}.Clean()
		if !ok || got.ConfigDir != want {
			t.Errorf("%s is keyed by %q (%v), want %q", dir, got.ConfigDir, ok, want)
		}
	}
}
