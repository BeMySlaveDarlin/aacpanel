package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/executor"
	"aacpanel/internal/historymove"
)

func TestMoveHistoryDoesTheTaskOnStdin(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("AACP_SESSIONS", "")
	t.Setenv("XDG_RUNTIME_DIR", root)
	from, to, project := filepath.Join(root, "old"), filepath.Join(root, "new"), filepath.Join(root, "shop")
	rel := filepath.Join("projects", historymove.Slug(project), "12345678-1234-4321-8765-123456789abc.jsonl")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(from, rel)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, rel), []byte("transcript"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(finish string) (int, string, string) {
		task, err := json.Marshal(executor.MoveTask{ID: "move", Project: project, From: from, To: to, Finish: finish, Until: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		var out, errs bytes.Buffer
		return runMoveHistory(bytes.NewReader(task), &out, &errs), out.String(), errs.String()
	}
	for _, finish := range []string{"", "commit"} {
		if code, out, errs := run(finish); code != 0 || out != "{}\n" {
			t.Fatalf("the move %q ended with %d, %q, %q", finish, code, out, errs)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(to, rel)); err != nil || string(raw) != "transcript" {
		t.Fatalf("the destination holds %q, %v", raw, err)
	}
	if code, _, errs := run("commit"); code == 0 || !strings.Contains(errs, "move.json") {
		t.Errorf("a commit of no move ended with %d, %q", code, errs)
	}
}
