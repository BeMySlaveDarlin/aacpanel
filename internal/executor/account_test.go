package executor

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
)

// panelRoot is a root of the panel for the executor, with the layout marker
// when it has one, and a file beside it no action may touch.
func panelRoot(t *testing.T, layout string) (root string, beside string) {
	t.Helper()
	base := t.TempDir()
	root, beside = filepath.Join(base, "root"), filepath.Join(base, "beside")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if layout != "" {
		if err := os.WriteFile(filepath.Join(root, "layout"), []byte(layout+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(beside, []byte("not the panel's"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	return root, beside
}

func accountRequest(kind action.Kind, contour, agent, name string) action.Request {
	return action.Request{ID: "a1", Kind: kind, Target: name, Account: &action.AccountRef{Contour: contour, Agent: agent}}
}

func homeOf(t *testing.T, detail string) action.AccountHome {
	t.Helper()
	var home action.AccountHome
	if err := json.Unmarshal([]byte(detail), &home); err != nil {
		t.Fatalf("the detail %q is no home: %v", detail, err)
	}
	return home
}

// snapshot is every path under dir with its mode.
func snapshot(t *testing.T, dir string) map[string]fs.FileMode {
	t.Helper()
	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = info.Mode()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The executor makes the home of an account under the panel's root it reads
// itself, for the user alone; making it again changes nothing, and a look
// at it changes nothing either and names the same directory.
func TestAnAccountHomeIsMadeUnderThePanelRoot(t *testing.T) {
	root, beside := panelRoot(t, "1")
	e := &Executor{}

	detail, err := e.Execute(t.Context(), accountRequest(action.AccountMake, "work", "claude", "one"))
	if err != nil {
		t.Fatal(err)
	}
	home := homeOf(t, detail)
	want := filepath.Join(root, "contours", "work", "claude", "accounts", "one")
	if home.Dir != want || home.Missing {
		t.Errorf("the home is %+v, want %s", home, want)
	}
	if st, err := os.Stat(want); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the home on disk is %v, %v", st, err)
	}
	if err := os.WriteFile(filepath.Join(root, "contours", "work", "claude", "shared", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))); len(home.Linked) != 1 {
		t.Errorf("made again the home links %q, want the new entry of shared/", home.Linked)
	}
	before := snapshot(t, root)
	if home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))); len(home.Linked)+len(home.Returned)+len(home.Detached) > 0 {
		t.Errorf("made a third time the home did %+v", home)
	}
	look := homeOf(t, mustExecute(t, e, accountRequest(action.AccountLook, "work", "claude", "one")))
	if look.Dir != want || look.Missing {
		t.Errorf("a look names %+v", look)
	}
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("making the home again or looking at it changed the root:\nbefore %v\nafter  %v", before, after)
	}
	if none := homeOf(t, mustExecute(t, e, accountRequest(action.AccountLook, "work", "claude", "two"))); !none.Missing ||
		none.Dir != filepath.Join(root, "contours", "work", "claude", "accounts", "two") {
		t.Errorf("a look at an account with no home says %+v", none)
	}
	if raw, err := os.ReadFile(beside); err != nil || string(raw) != "not the panel's" {
		t.Errorf("the file beside the root is %q, %v", raw, err)
	}
}

// A host whose panel has no root of its own yet makes no homes of accounts,
// and says why: the request is refused before anything is written.
func TestAnAccountHomeNeedsThePanelRoot(t *testing.T) {
	root, _ := panelRoot(t, "")
	e := &Executor{}
	for _, kind := range []action.Kind{action.AccountMake, action.AccountLook} {
		_, err := e.Execute(t.Context(), accountRequest(kind, "work", "claude", "one"))
		if !errors.Is(err, action.ErrNoLayout) {
			t.Errorf("%s on a host without the root gave %v", kind, err)
		}
	}
	if resp := action.Failed("a1", action.ErrNoLayout, 0); resp.Code != action.NoLayout || !strings.Contains(resp.Error, "migrate") {
		t.Errorf("the refusal travels as %+v", resp)
	}
	if got := snapshot(t, root); len(got) != 1 {
		t.Errorf("the root without a layout gained %v", got)
	}
}

// No name takes a home out of the root: what is not one plain entry of a
// directory is refused, and nothing is written anywhere.
func TestAnAccountHomeStaysInTheRoot(t *testing.T) {
	root, _ := panelRoot(t, "1")
	base := filepath.Dir(root)
	before := snapshot(t, base)
	e := &Executor{}
	for _, c := range [][3]string{
		{"..", "claude", "one"}, {"work", "claude", ".."}, {"work/../..", "claude", "one"},
		{"work", "claude", "../../../beside"}, {"work", "../codex", "one"}, {"work", "agy", "one"},
	} {
		if _, err := e.Execute(t.Context(), accountRequest(action.AccountMake, c[0], c[1], c[2])); err == nil {
			t.Errorf("a home of %q went in", c)
		}
	}
	if after := snapshot(t, base); !maps.Equal(before, after) {
		t.Errorf("a refused home wrote:\nbefore %v\nafter  %v", before, after)
	}
}

func mustExecute(t *testing.T, e *Executor, req action.Request) string {
	t.Helper()
	detail, err := e.Execute(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}
