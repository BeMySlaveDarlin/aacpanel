package shadow

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// homeOf is a home of a person: dotfiles, the directory of agy's sign-in
// mark, a project, agy's own .gemini — and a link of their own that leads
// nowhere.
func homeOf(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home", "u")
	for rel, body := range map[string]string{
		".gitconfig":      "[user]\n\tname = u\n",
		".ssh/id_ed25519": "key",
		".config/antigravity/credential-user-scope": "user-scope",
		"src/app/main.go":                "package main\n",
		".gemini/config/mcp_config.json": "{}",
	} {
		write(t, filepath.Join(home, rel), body)
	}
	if err := os.Symlink("/nowhere/at/all", filepath.Join(home, ".broken")); err != nil {
		t.Fatal(err)
	}
	return home
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree is every path under root with what it is: a link by its target, a
// file by its content and mode, a directory by its mode — skipping the
// subtree of skip.
func tree(t *testing.T, root, skip string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skip != "" && path == skip {
			return filepath.SkipDir
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[path] = "-> " + to
		case info.IsDir():
			out[path] = info.Mode().String()
		default:
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] = info.Mode().String() + " " + string(raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// TestAProfileLinksTheHomeButItsOwn: a profile of agy that is not there is
// made for the user alone, with a link to every entry of the home — the
// sign-in mark agy reads in ~/.config reached through it — but to agy's
// .gemini and to the directory of the profiles it lies in. The home is not
// written to.
func TestAProfileLinksTheHomeButItsOwn(t *testing.T) {
	home := homeOf(t)
	profiles := filepath.Join(home, AgyProfiles)
	before := tree(t, home, profiles)
	dir := AgyProfile(home, "work")

	r, err := Agy(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".broken", ".config", ".gitconfig", ".ssh", "src"}
	if !slices.Equal(r.Linked, want) || len(r.Unlinked) > 0 || len(r.Apart) > 0 {
		t.Errorf("the tidy did %+v, want %q linked", r, want)
	}
	if got := names(t, dir); !slices.Equal(got, want) {
		t.Errorf("the profile holds %q, want %q", got, want)
	}
	for _, name := range want {
		if to, err := os.Readlink(filepath.Join(dir, name)); err != nil || to != filepath.Join(home, name) {
			t.Errorf("%s leads to %q (%v)", name, to, err)
		}
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the profile is %v, %v: made for the user alone", st.Mode(), err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".config", "antigravity", "credential-user-scope")); err != nil || string(raw) != "user-scope" {
		t.Errorf("agy in the profile does not see its sign-in mark: %q, %v", raw, err)
	}
	if after := tree(t, home, profiles); !maps.Equal(before, after) {
		t.Errorf("the tidy wrote into the home:\nbefore %v\nafter  %v", before, after)
	}

	again := tree(t, dir, "")
	if r, err := Agy(home, dir); err != nil || !r.Clean() || len(r.Apart) > 0 {
		t.Errorf("a tidy run again did %+v (%v)", r, err)
	}
	if after := tree(t, dir, ""); !maps.Equal(again, after) {
		t.Errorf("a tidy run again changed the profile:\nbefore %v\nafter  %v", again, after)
	}
}

// TestATidyFollowsTheHome: an entry new in the home gets its link, a link of
// the tidy's whose entry left the home goes, a file, a directory and a link
// to a disk not mounted now the profile holds of its own stay as they are and
// are named, and its .gemini is neither.
func TestATidyFollowsTheHome(t *testing.T) {
	home := homeOf(t)
	dir := AgyProfile(home, "work")
	if _, err := Agy(home, dir); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, AgyOwn, "antigravity-cli", "conversations", "c1.pb"), "conversation")
	if err := os.Remove(filepath.Join(dir, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".gitconfig"), "[user]\n\tname = work\n")
	write(t, filepath.Join(dir, "notes", "todo"), "mine")
	usb := filepath.Join(t.TempDir(), "unmounted", "photos")
	if err := os.Symlink(usb, filepath.Join(dir, "usb")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".bashrc"), "export X=1\n")
	if err := os.RemoveAll(filepath.Join(home, "src")); err != nil {
		t.Fatal(err)
	}

	look, err := LookAgy(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "src")); err != nil {
		t.Errorf("a look took the link out: %v", err)
	}
	r, err := Agy(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Linked, []string{".bashrc"}) || !slices.Equal(r.Unlinked, []string{"src"}) || !slices.Equal(r.Apart, []string{".gitconfig", "notes", "usb"}) {
		t.Errorf("the tidy did %+v", r)
	}
	if !slices.Equal(look.Linked, r.Linked) || !slices.Equal(look.Unlinked, r.Unlinked) || !slices.Equal(look.Apart, r.Apart) {
		t.Errorf("a look says %+v, the tidy did %+v", look, r)
	}
	if _, err := os.Lstat(filepath.Join(dir, "src")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link of an entry gone stays: %v", err)
	}
	if to, err := os.Readlink(filepath.Join(dir, "usb")); err != nil || to != usb {
		t.Errorf("the person's link to a disk not mounted is %q (%v)", to, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".gitconfig")); err != nil || string(raw) != "[user]\n\tname = work\n" {
		t.Errorf("the profile's own .gitconfig is %q (%v)", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, AgyOwn, "antigravity-cli", "conversations", "c1.pb")); err != nil || string(raw) != "conversation" {
		t.Errorf("the profile's conversations are %q (%v)", raw, err)
	}
	if st, err := os.Lstat(filepath.Join(dir, ".broken")); err != nil || st.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the link to a link of the home that leads nowhere went: %v", err)
	}
}

// TestAShadowNeverLinksItsWayIn: a shadow elsewhere in the home links
// everything but the entry it lies in and the profiles of
// ~/.gemini-profiles, a shadow over the home is refused, and a look at one
// that is not there says so.
func TestAShadowNeverLinksItsWayIn(t *testing.T) {
	home := homeOf(t)
	if _, err := Agy(home, AgyProfile(home, "other")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "agents", "work")
	for range 2 {
		if _, err := Agy(home, dir); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(t, dir); !slices.Equal(got, []string{".broken", ".config", ".gitconfig", ".ssh", "src"}) {
		t.Errorf("a shadow in ~/agents holds %q", got)
	}
	for _, over := range []string{home, filepath.Dir(home)} {
		if _, err := Agy(home, over); err == nil || !strings.Contains(err.Error(), "holds the home") {
			t.Errorf("a shadow at %s is not refused: %v", over, err)
		}
	}
	if _, err := LookAgy(home, AgyProfile(home, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a look at no profile says %v", err)
	}
}
