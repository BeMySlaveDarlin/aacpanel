package historymove

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const sid = "12345678-1234-4321-8765-123456789abc"

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) (string, string, string, []string) {
	t.Helper()
	from, to := filepath.Join(t.TempDir(), "old"), filepath.Join(t.TempDir(), "new")
	project := "/srv/proj/shop"
	files := []string{
		"projects/" + Slug(project) + "/" + sid + ".jsonl",
		"projects/" + Slug(project) + "/" + sid + "/subagents/agent-a.jsonl",
		"projects/" + Slug(project) + "/memory/MEMORY.md",
		"file-history/" + sid + "/edited@v1",
		"session-env/" + sid + "/env",
		"tasks/session-12345678/1.json",
		"todos/" + sid + "-agent-a.json",
		"plans/" + sid + ".md",
		"teams/" + sid + "/config.json",
		"session-models/" + sid + ".json",
	}
	for _, rel := range files {
		put(t, filepath.Join(from, rel), rel)
	}
	put(t, filepath.Join(from, "plans/word-named-plan.md"), "unrelated")
	put(t, filepath.Join(from, "projects/"+Slug(project)+"-other/unrelated.jsonl"), "unrelated")
	put(t, filepath.Join(to, files[2]), files[2])
	put(t, filepath.Join(to, "projects/"+Slug(project)+"/old.jsonl"), "already here")
	return project, from, to, files
}
func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
	}
}
func TestMoveCarriesOwnedFilesAndMergesIdenticalFiles(t *testing.T) {
	project, from, to, files := fixture(t)
	m, err := Prepare(t.Context(), "move", project, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(t.Context(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, rel := range files {
		assertFile(t, filepath.Join(to, rel), rel)
		if _, err := os.Stat(filepath.Join(from, rel)); !os.IsNotExist(err) {
			t.Fatalf("source remains: %s: %v", rel, err)
		}
	}
	assertFile(t, filepath.Join(from, "plans/word-named-plan.md"), "unrelated")
	assertFile(t, filepath.Join(to, "projects/"+Slug(project)+"/old.jsonl"), "already here")
	if err := Pending([]string{from, to}, project); err == nil {
		t.Fatal("a launch during the map commit was admitted")
	}
	if err := Finish(t.Context(), "move", project, from, to, true); err != nil {
		t.Fatal(err)
	}
	if err := Pending([]string{from, to}, project); err != nil {
		t.Fatal(err)
	}
}
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			// An empty shelf stays after a move.
			if rel != shelf {
				out[rel+"/"] = ""
			}
			return nil
		}
		raw, err := os.ReadFile(path)
		out[rel] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func TestMoveClashChangesNothing(t *testing.T) {
	project, from, to, files := fixture(t)
	put(t, filepath.Join(to, files[3]), "a different snapshot")
	old, new := snapshot(t, from), snapshot(t, to)
	_, err := Prepare(t.Context(), "move", project, from, to)
	if err == nil || !strings.Contains(err.Error(), "clash") {
		t.Fatalf("clash: %v", err)
	}
	if !reflect.DeepEqual(old, snapshot(t, from)) || !reflect.DeepEqual(new, snapshot(t, to)) {
		t.Fatal("a refused merge changed files")
	}
}
func TestMoveRollbackRestoresBothAccounts(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "map failure", true: "late live session"}[late], func(t *testing.T) {
			project, from, to, _ := fixture(t)
			old, new := snapshot(t, from), snapshot(t, to)
			m, err := Prepare(t.Context(), "move", project, from, to)
			if err != nil {
				t.Fatal(err)
			}
			err = m.Apply(t.Context(), func() error {
				if late {
					return errors.New("session opened")
				}
				return nil
			})
			if late {
				if err == nil {
					t.Fatal("late refusal ignored")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := Finish(t.Context(), "move", project, from, to, false); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(old, snapshot(t, from)) || !reflect.DeepEqual(new, snapshot(t, to)) {
				t.Fatal("rollback did not restore both accounts")
			}
		})
	}
}
func TestMoveRefusesLinksIntoOtherData(t *testing.T) {
	project, from, to, files := fixture(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(from, "projects/"+Slug(project)+"/linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(t.Context(), "move", project, from, to); err == nil {
		t.Fatal("source link accepted")
	}
	if err := os.Remove(filepath.Join(from, "projects/"+Slug(project)+"/linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(to, "file-history")); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(t.Context(), "move", project, from, to); err == nil {
		t.Fatalf("destination link for %s accepted", files[3])
	}
}

func TestMoveRefusesFilesCreatedDuringCopy(t *testing.T) {
	project, from, to, _ := fixture(t)
	before := snapshot(t, to)
	m, err := Prepare(t.Context(), "move", project, from, to)
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(from, "projects", Slug(project), "late.jsonl")
	err = m.Apply(t.Context(), func() error { put(t, late, "a late transcript"); return nil })
	if err == nil {
		t.Fatal("a new source file was silently left only in the disposable backup")
	}
	assertFile(t, late, "a late transcript")
	if !reflect.DeepEqual(before, snapshot(t, to)) {
		t.Fatal("late refusal changed the destination")
	}
}

// accounted lays the history of a contour out as the panel's root does: the
// contour's config directory is a link to the home of an account, whose
// entries are links into shared/.
func accounted(t *testing.T, plain string) (config, home, shared string) {
	t.Helper()
	agent := filepath.Join(t.TempDir(), "contours", "work", "claude")
	home, shared = filepath.Join(agent, "accounts", "one"), filepath.Join(agent, "shared")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(plain, shared); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Symlink(filepath.Join(shared, e.Name()), filepath.Join(home, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	config = filepath.Join(t.TempDir(), "work")
	if err := os.Symlink(home, config); err != nil {
		t.Fatal(err)
	}
	return config, home, shared
}

func calm() error { return nil }

func TestMoveReachesTheHistoryAccountsShare(t *testing.T) {
	for _, source := range []bool{true, false} {
		t.Run(map[bool]string{true: "source", false: "destination"}[source], func(t *testing.T) {
			project, from, to, files := fixture(t)
			var home, old, new string
			if source {
				from, home, old = accounted(t, from)
				new = to
			} else {
				to, home, new = accounted(t, to)
				old = from
			}
			was, had := snapshot(t, old), snapshot(t, new)
			if err := Run(t.Context(), "undone", project, from, to, calm); err != nil {
				t.Fatal(err)
			}
			for _, config := range []string{from, home} {
				if err := Pending([]string{config}, project); (err == nil) != (config == home && !source) {
					t.Errorf("the unfinished move seen from %s: %v", config, err)
				}
			}
			if err := Finish(t.Context(), "undone", project, from, to, false); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(was, snapshot(t, old)) || !reflect.DeepEqual(had, snapshot(t, new)) {
				t.Fatal("the undo did not restore both contours")
			}
			if err := Run(t.Context(), "kept", project, from, to, calm); err != nil {
				t.Fatal(err)
			}
			if err := Finish(t.Context(), "kept", project, from, to, true); err != nil {
				t.Fatal(err)
			}
			for _, rel := range files {
				assertFile(t, filepath.Join(new, rel), rel)
			}
		})
	}
}

// A process killed under a move leaves its record behind, and the undo that
// comes after takes away what the move made and nothing else.
func TestMoveIsUndoneAfterItsProcessDied(t *testing.T) {
	for _, death := range []string{"after the copies", "halfway through a file", "before the file of the last line", "halfway through a line"} {
		t.Run(death, func(t *testing.T) {
			project, from, to, _ := fixture(t)
			old, new := snapshot(t, from), snapshot(t, to)
			func() {
				defer func() { _ = recover() }()
				_ = Run(t.Context(), "move", project, from, to, func() error { panic("killed") })
			}()
			log := filepath.Join(from, shelf, "move", "made.log")
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			var last made
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last.File == "" {
				t.Fatalf("the log ends with %q, %v", lines[len(lines)-1], err)
			}
			switch death {
			case "halfway through a file":
				put(t, filepath.Join(to, last.File), "ha")
			case "before the file of the last line":
				if err := os.Remove(filepath.Join(to, last.File)); err != nil {
					t.Fatal(err)
				}
			case "halfway through a line":
				put(t, log, string(raw)+`{"File":"proj`)
			}
			if err := Finish(t.Context(), "move", project, from, to, false); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(old, snapshot(t, from)) || !reflect.DeepEqual(new, snapshot(t, to)) {
				t.Fatal("the undo did not restore both contours")
			}
			if err := Pending([]string{from}, project); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The service asks for the undo of a move it gave up on while the unit of that
// move may still be copying.
func TestTheUndoWaitsForTheMoveUnderWay(t *testing.T) {
	project, from, to, _ := fixture(t)
	old, new := snapshot(t, from), snapshot(t, to)
	undone := make(chan error, 1)
	err := Run(t.Context(), "move", project, from, to, func() error {
		go func() { undone <- Finish(t.Context(), "move", project, from, to, false) }()
		select {
		case err := <-undone:
			t.Errorf("the undo came through under the move: %v", err)
			undone <- err
		case <-time.After(300 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-undone; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(old, snapshot(t, from)) || !reflect.DeepEqual(new, snapshot(t, to)) {
		t.Fatal("the undo after the move did not restore both contours")
	}
}

func TestMoveOutOfTimeUndoesItself(t *testing.T) {
	project, from, to, _ := fixture(t)
	old, new := snapshot(t, from), snapshot(t, to)
	ctx, cancel := context.WithCancel(t.Context())
	if err := Run(ctx, "move", project, from, to, func() error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a move out of time gave %v", err)
	}
	if !reflect.DeepEqual(old, snapshot(t, from)) || !reflect.DeepEqual(new, snapshot(t, to)) {
		t.Fatal("a move out of time left files behind")
	}
	if err := Run(ctx, "late", project, from, to, calm); !errors.Is(err, context.Canceled) {
		t.Fatalf("a move that came after its time gave %v", err)
	}
}
