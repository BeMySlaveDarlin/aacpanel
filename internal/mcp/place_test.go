package mcp

import (
	"encoding/json"
	"os"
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
