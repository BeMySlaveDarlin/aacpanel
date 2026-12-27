package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/historymove"
	"aacpanel/internal/stream"
)

// movesHistory is the test binary as the executor's own, started for MoveFlag.
func movesHistory() int {
	var task MoveTask
	if err := json.NewDecoder(os.Stdin).Decode(&task); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := MoveHistory(context.Background(), task); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("{}")
	return 0
}

func moveFixture(t *testing.T) (action.Request, string) {
	t.Helper()
	root, project := launchDir(t, "shop")
	from, to := filepath.Join(root, "old"), filepath.Join(root, "new")
	for _, dir := range []string{from, to} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", root)
	t.Setenv(registry.HomeEnv, strings.Join([]string{from, to}, string(os.PathListSeparator)))
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv(sessionsEnv, "")
	t.Setenv("XDG_RUNTIME_DIR", root)
	procFS(t)
	fakeSystemdRun(t)
	t.Setenv(launcherEnv, os.Args[0])
	path := filepath.Join(from, "projects", historymove.Slug(project), "12345678-1234-4321-8765-123456789abc.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("transcript"), 0o600); err != nil {
		t.Fatal(err)
	}
	return action.Request{ID: "apply", Kind: action.ProjectMove, Target: project, Move: &action.ProjectMoveSpec{ID: "move", From: from, To: to}}, path
}

func TestProjectMoveRefusesLiveSessionsInEveryContour(t *testing.T) {
	for _, kind := range []string{"source", "destination", "codex", "worktree"} {
		t.Run(kind, func(t *testing.T) {
			r, path := moveFixture(t)
			procFS(t, fakeProc{pid: 717, comm: "claude", start: "123"})
			cwd := r.Target
			if kind == "worktree" {
				cwd = filepath.Join(filepath.Dir(r.Target), "linked")
				if err := os.Mkdir(cwd, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cwd, ".git"), []byte("gitdir: "+filepath.Join(r.Target, ".git/worktrees/linked")), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			config := r.Move.From
			if kind == "destination" {
				config = r.Move.To
			}
			if kind == "codex" {
				if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(map[string]any{"agent": "codex", "name": "busy-codex", "holder": 717, "cwd": cwd, "contour": "new"})
				if err := os.WriteFile(filepath.Join(stream.Dir(), "thread.json"), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				sessionFilesIn(t, filepath.Join(config, "sessions"), fakeSession{pid: 717, name: "busy-claude", cwd: cwd, start: "123"})
			}
			_, err := (&Executor{}).Execute(t.Context(), r)
			if err == nil || !strings.Contains(err.Error(), "busy-") {
				t.Fatalf("live session was not named: %v", err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("refusal lost source", err)
			}
		})
	}
}
func TestProjectMoveKeepsUndoAcrossExecutorRestart(t *testing.T) {
	r, path := moveFixture(t)
	if _, err := (&Executor{}).Execute(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []action.Kind{action.SessionOpen, action.SessionResume} {
		req := action.Request{Kind: kind, Target: "shop", Project: &action.Project{Session: "shop", Path: r.Target}, Resume: "12345678-1234-4321-8765-123456789abc"}
		if _, err := (&Executor{}).Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "unfinished move") {
			t.Fatalf("launch passed pending move: %v", err)
		}
	}
	r.Move.Finish = "rollback"
	if _, err := (&Executor{}).Execute(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "transcript" {
		t.Fatalf("undo: %q %v", raw, err)
	}
}

func TestProjectMoveRefusesAContradictingHostRouter(t *testing.T) {
	r, path := moveFixture(t)
	registryFile := filepath.Join(filepath.Dir(r.Target), "registry")
	body := "old|" + r.Target + "/|" + r.Move.From + "|-\nnew|*|" + r.Move.To + "|-\n"
	if err := os.WriteFile(registryFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.RegistryEnv, registryFile)
	if _, err := (&Executor{}).Execute(t.Context(), r); err == nil || !strings.Contains(err.Error(), "host router") {
		t.Fatalf("wrong account admitted: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("refusal moved the source", err)
	}
}

func TestMovedProjectTrustUsesItsDestinationAccount(t *testing.T) {
	r, _ := moveFixture(t)
	p := project{Path: r.Target, ConfigDir: r.Move.To, FromMap: true}
	if _, err := trustProjectFor(p); err != nil {
		t.Fatal(err)
	}
	trusted, err := projectTrustedFor(p)
	if err != nil || !trusted {
		t.Fatalf("destination trust: %v %v", trusted, err)
	}
	if _, err := os.Stat(filepath.Join(r.Move.From, ".claude.json")); !os.IsNotExist(err) {
		t.Fatal("source account was changed", err)
	}
}

// The history of a project moves between the directories of contours the
// host lists, never into the home of an account: that path is the
// executor's to build from the account's names.
func TestProjectMoveRefusesTheHomeOfAnAccount(t *testing.T) {
	r, path := moveFixture(t)
	root, _ := panelRoot(t, "1")
	mustExecute(t, &Executor{}, accountRequest(action.AccountMake, "work", "claude", "one"))
	r.Move.To = filepath.Join(root, "contours", "work", "claude", "accounts", "one")
	if _, err := (&Executor{}).Execute(t.Context(), r); err == nil || !strings.Contains(err.Error(), "not a known contour") {
		t.Fatalf("a move into the home of an account gave %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the refusal moved the source", err)
	}
}

// The unit of the executor is closed to transcripts, and the history moves
// all the same: only the unit started for it opens the files.
func TestProjectMoveNeedsNoSightOfTheHistory(t *testing.T) {
	r, path := moveFixture(t)
	projects := filepath.Join(r.Move.From, "projects")
	dir := t.TempDir()
	args, script := filepath.Join(dir, "args"), filepath.Join(dir, "systemd-run")
	body := `#!/bin/sh
printf '%s\n' "$@" >> ` + args + `
while [ "$1" != "--" ]; do shift; done
shift
chmod 700 ` + projects + `
"$@"
rc=$?
chmod 000 ` + projects + `
exit $rc
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, script)
	if err := os.Chmod(projects, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(projects, 0o700) })
	for _, finish := range []string{"", "commit"} {
		r.Move.Finish = finish
		if _, err := (&Executor{}).Execute(t.Context(), r); err != nil {
			t.Fatalf("the move %q from a closed directory: %v", finish, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(r.Move.To, strings.TrimPrefix(path, r.Move.From)))
	if err != nil || string(raw) != "transcript" {
		t.Fatalf("the destination holds %q, %v", raw, err)
	}
	if raw, err = os.ReadFile(args); err != nil || strings.Count(string(raw), "--property=RuntimeMaxSec=300s\n") != 2 {
		t.Errorf("the units of the move are not bounded: %s %v", raw, err)
	}
}

// The unit of a move goes on when the executor stops waiting for it, so the
// task tells it when to give up, with the time for its undo left.
func TestProjectMoveGivesUpBeforeTheExecutorDoes(t *testing.T) {
	r, path := moveFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), moveUndo)
	defer cancel()
	if _, err := (&Executor{}).Execute(ctx, r); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("a move with no time but for its undo gave %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the source moved", err)
	}
	r.Move.Finish = "rollback"
	if _, err := (&Executor{}).Execute(ctx, r); err != nil {
		t.Fatalf("the undo has the whole time: %v", err)
	}
	if left := action.Timeout(action.ProjectMove, 0); left < moveUndo+3*time.Minute {
		t.Errorf("a move has %s, its undo %s of them", left, moveUndo)
	}
}
