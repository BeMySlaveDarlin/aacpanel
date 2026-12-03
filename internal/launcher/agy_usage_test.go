package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

// The poll looks for agy where the installer does, in the installer's order:
// the program the installer chose, else PATH, else where Google's install
// script puts it. A chosen program that is gone is not looked past: the
// person chose it, and agy elsewhere is not what they chose.
func TestAgyProgramIsLookedForAsTheInstallerDoes(t *testing.T) {
	program := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name                 string
		chosen, path, native bool
		chosenGone           bool
		want                 string
	}{
		{name: "nowhere"},
		{name: "native", native: true, want: "native"},
		{name: "path before native", path: true, native: true, want: "path"},
		{name: "chosen before all", chosen: true, path: true, native: true, want: "chosen"},
		{name: "chosen and gone", chosenGone: true, path: true, native: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			home, bin := filepath.Join(root, "home"), filepath.Join(root, "bin")
			places := map[string]string{
				"chosen": filepath.Join(root, "chosen", "agy"),
				"path":   filepath.Join(bin, "agy"),
				"native": filepath.Join(home, ".local", "bin", "agy"),
			}
			if err := os.MkdirAll(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("PATH", bin)
			t.Setenv(agyProgramEnv, "")
			if c.chosen || c.chosenGone {
				t.Setenv(agyProgramEnv, " "+places["chosen"]+" ")
			}
			for name, there := range map[string]bool{"chosen": c.chosen, "path": c.path, "native": c.native} {
				if there {
					program(t, places[name])
				}
			}
			got, found := AgyProgram()
			if c.want == "" {
				if found {
					t.Fatalf("agy was found at %s", got)
				}
				return
			}
			if !found || got != places[c.want] {
				t.Errorf("agy is %q (found %v), want the %s one, %s", got, found, c.want, places[c.want])
			}
		})
	}
}
