package install

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/codex"
)

// synced is every file the tests synced, by its name, and whether a file
// stood at that name when it was synced.
var synced sync.Map

func TestMain(m *testing.M) {
	// No test here can see whether a byte reached the disk, and a sync costs
	// as long as the other writers of the disk make it: on a busy disk the
	// syncs, not the tests, set the time of the package. A sync is written
	// down instead, for the test of where it stands.
	syncFile = func(f *os.File) error {
		_, err := os.Stat(f.Name())
		synced.Store(f.Name(), err == nil)
		return nil
	}
	codex.StopPoll = 10 * time.Millisecond
	os.Exit(m.Run())
}

// A file written whole is synced under its temporary name, before the rename
// puts it in place, and a line of the manifest is synced in the manifest:
// with the syncs off for the tests, nothing else says the installer syncs.
func TestWhatTheInstallerWritesIsSyncedBeforeItStands(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "host.env")
	if err := os.WriteFile(path, []byte("OLD=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, []byte("NEW=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeRename := false
	synced.Range(func(name, stood any) bool {
		n := name.(string)
		if filepath.Dir(n) == dir && strings.HasPrefix(filepath.Base(n), ".host.env.") && stood.(bool) {
			beforeRename = true
		}
		return true
	})
	if !beforeRename {
		t.Error("a file written whole was not synced before it was renamed into place")
	}

	m := &Manifest{Path: filepath.Join(dir, "manifest")}
	if err := m.Append(Entry{Step: "s", Kind: "file", Target: "/x"}); err != nil {
		t.Fatal(err)
	}
	if stood, ok := synced.Load(m.Path); !ok || !stood.(bool) {
		t.Error("a line of the manifest was not synced")
	}
}
