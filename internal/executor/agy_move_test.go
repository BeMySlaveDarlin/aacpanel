package executor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/stream"
)

func initGitWorktree(t *testing.T, root string) (mainDir, wtDir string) {
	t.Helper()
	mainDir = filepath.Join(root, "repo-main")
	wtDir = filepath.Join(root, "repo-wt")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	runGit(mainDir, "init", "-q", "-b", "main")
	runGit(mainDir, "config", "user.email", "test@example.com")
	runGit(mainDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainDir, "add", "README.md")
	runGit(mainDir, "commit", "-q", "-m", "init")
	runGit(mainDir, "worktree", "add", "-q", "-b", "feat-wt", wtDir)
	return mainDir, wtDir
}

func TestMoveAgySelfAcrossGitWorktree(t *testing.T) {
	const (
		leadConv       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		oldConv        = "11111111-2222-4333-8444-555555555555"
		newConv        = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
		grandchildConv = "cccccccc-dddd-4eee-8fff-000000000001"
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainDir, wtDir := initGitWorktree(t, root)
	t.Setenv(projectRootsEnv, root)

	rt, err := os.MkdirTemp("/tmp", "agymv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	agyHome := filepath.Join(t.TempDir(), ".gemini")
	if err := os.MkdirAll(agyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)
	t.Setenv(sessionsEnv, t.TempDir())

	// Live parent session ("lead") and live Gemini child ("worker") mid-turn in mainDir.
	_ = addFakeAgyHolder(t, proc, agyHome, mainDir, leadConv, "lead", 4100)
	worker := addFakeAgyHolder(t, proc, agyHome, mainDir, oldConv, "worker", 4200)
	worker.mu.Lock()
	worker.state.Busy = true
	worker.state.Parent = "lead"
	worker.state.Model = "gemini-4-pro"
	worker.state.Effort = "high"
	worker.state.Mode = agy.ModeAuto
	worker.mu.Unlock()
	worker.writeSummary()

	// Seed opening record (lead -> worker) and child record (worker -> grandchild).
	if err := stream.KeepOpened(oldConv, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: leadConv},
		Session:      "worker",
		SessionID:    oldConv,
		Agent:        agy.Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner(grandchildConv, stream.SessionOwner{Name: "worker", Conversation: oldConv}); err != nil {
		t.Fatal(err)
	}

	// Seed role and checklist in mainDir; worktree shares the same git common dir key.
	oldPlace := mcp.Place{ConfigDir: agyHome, Dir: mainDir}
	if _, err := role.Keep(role.Dir(), oldPlace, "worker", "Worktree implementer", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "worker", SessionID: oldConv, Agy: true},
		[]checklist.Item{{Text: "Finish move", Status: checklist.Active}}, "in progress", time.Now()); err != nil {
		t.Fatal(err)
	}

	logPath := fakeLauncher(t, launcher.Report{
		Session:      "worker",
		Dir:          wtDir,
		Agent:        7101,
		Transport:    launcher.TransportStream,
		Conversation: newConv,
	})
	e := &Executor{poll: 10 * time.Millisecond, soft: time.Second}
	req := action.Request{
		ID:           "move-self-1",
		Kind:         action.SessionMove,
		Target:       "worker",
		Conversation: oldConv,
		Text:         "Continue work in the feat-wt worktree",
		Project: &action.Project{
			Path:    wtDir,
			Session: "worker",
			Contour: "personal",
			Parent:  "lead",
			Launch:  json.RawMessage(`{"agent":"agy"}`),
		},
	}

	detail, newName, ownership, err := e.Move(context.Background(), req)
	if err != nil {
		t.Fatalf("Move self failed: %v", err)
	}
	if newName != "worker" || !strings.Contains(detail, wtDir) {
		t.Fatalf("Move self returned (%q, %q), want worker in %s", newName, detail, wtDir)
	}

	// Verify launcher received the source conversation id, fork=true, switchedFrom, new cwd and live settings.
	spec := readLauncherSpec(t, logPath)
	if spec.Dir != wtDir || spec.Session != "worker" || spec.Resume != oldConv || spec.Parent != "lead" ||
		spec.ReplaceConversation != oldConv || spec.Agy == nil || !spec.Agy.Fork ||
		spec.Agy.SwitchedFrom != oldConv || spec.Agy.Home != agyHome ||
		spec.Agy.Model != "gemini-4-pro" || spec.Agy.Effort != "high" || spec.Agy.Mode != agy.ModeAuto ||
		spec.Agy.Intent != "Continue work in the feat-wt worktree" ||
		spec.Agy.Owner == nil || spec.Agy.Owner.Conversation != leadConv {
		t.Fatalf("unexpected launcher spec: %+v agy=%+v", spec, spec.Agy)
	}

	// Verify old mid-turn holder received OpClose with AfterTurn: true (in-flight turn not aborted).
	if last := worker.lastReq(); last.Op != agy.OpClose || !last.AfterTurn {
		t.Fatalf("old holder last req = %+v, want OpClose{AfterTurn: true}", last)
	}

	// Verify opening record moved to newConv and removed from oldConv.
	if got := stream.OwnerOf(newConv); got.Conversation != leadConv || got.Name != "lead" {
		t.Fatalf("new opening owner = %+v, want lead/%s", got, leadConv)
	}
	if _, err := os.Stat(stream.OpenedPath(oldConv)); !os.IsNotExist(err) {
		t.Fatalf("old opening record was not removed: stat err = %v", err)
	}

	// Verify ownership transfer and grandchild opening record migration.
	if ownership == nil || ownership.From != oldConv || ownership.Conversation != newConv || ownership.Name != "worker" {
		t.Fatalf("ownership = %+v, want %s -> %s (worker)", ownership, oldConv, newConv)
	}
	if got := stream.OwnerOf(grandchildConv); got.Conversation != newConv || got.Name != "worker" {
		t.Fatalf("grandchild owner = %+v, want worker/%s", got, newConv)
	}

	// Register the live forked holder while the old holder is still finishing its
	// turn (AfterTurn: true): checkChild must still find the moved session via the
	// superseded mark on oldConv.
	_ = addFakeAgyHolder(t, proc, agyHome, wtDir, newConv, "worker", 7101)
	checked, err := e.checkChild("worker", leadConv)
	if err != nil || checked != newConv {
		t.Fatalf("checkChild after self-move = (%q, %v), want %q", checked, err, newConv)
	}

	// Verify role and checklist are still readable in the worktree (shared common git dir).
	newPlace := mcp.Place{ConfigDir: agyHome, Dir: wtDir}
	if got := role.Read(role.Dir(), newPlace, "worker"); got == nil || got.Role != "Worktree implementer" {
		t.Fatalf("role in worktree = %+v", got)
	}
	if got := checklist.Read(checklist.Dir(), newPlace, "worker"); got == nil || len(got.Items) != 1 || got.Items[0].Text != "Finish move" {
		t.Fatalf("checklist in worktree = %+v", got)
	}
}

func TestMoveAgyChildByParentAndNonGitCarryOver(t *testing.T) {
	const (
		leadConv = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		oldConv  = "11111111-2222-4333-8444-555555555555"
		newConv  = "88888888-9999-4aaa-8bbb-cccccccccccc"
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirA := filepath.Join(root, "proj-a")
	dirB := filepath.Join(root, "proj-b")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(projectRootsEnv, root)

	rt, err := os.MkdirTemp("/tmp", "agymvc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	agyHome := filepath.Join(t.TempDir(), ".gemini")
	if err := os.MkdirAll(agyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)
	t.Setenv(sessionsEnv, t.TempDir())

	_ = addFakeAgyHolder(t, proc, agyHome, dirA, leadConv, "lead", 4101)
	child := addFakeAgyHolder(t, proc, agyHome, dirA, oldConv, "worker", 4201)
	child.mu.Lock()
	child.state.Busy = false
	child.state.Parent = "lead"
	child.mu.Unlock()
	child.writeSummary()

	if err := stream.KeepOpened(oldConv, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: leadConv},
		Session:      "worker",
		SessionID:    oldConv,
		Agent:        agy.Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}
	// Seed non-git role and checklist in dirA so Move copies them to dirB and cleans dirA.
	oldPlace := mcp.Place{ConfigDir: agyHome, Dir: dirA}
	if _, err := role.Keep(role.Dir(), oldPlace, "worker", "QA runner", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "worker", SessionID: oldConv, Agy: true},
		[]checklist.Item{{Text: "Run smoke suite", Status: checklist.Pending}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}

	logPath := fakeLauncher(t, launcher.Report{
		Session:      "worker",
		Dir:          dirB,
		Agent:        7201,
		Transport:    launcher.TransportStream,
		Conversation: newConv,
	})
	e := &Executor{poll: 10 * time.Millisecond, soft: time.Second}
	req := action.Request{
		ID:           "move-child-1",
		Kind:         action.SessionMove,
		Target:       "worker",
		Conversation: oldConv,
		Caller:       leadConv,
		// Optional intent omitted on parent child-move.
		Project: &action.Project{
			Path:    dirB,
			Session: "worker",
			Contour: "personal",
			Parent:  "lead",
			Launch:  json.RawMessage(`{"agent":"agy"}`),
		},
	}

	_, newName, ownership, err := e.Move(context.Background(), req)
	if err != nil {
		t.Fatalf("Move child failed: %v", err)
	}
	if newName != "worker" {
		t.Fatalf("newName = %q, want worker", newName)
	}
	spec := readLauncherSpec(t, logPath)
	if spec.Dir != dirB || spec.Resume != oldConv || spec.Agy == nil || !spec.Agy.Fork || spec.Agy.Intent != "" {
		t.Fatalf("child launcher spec = %+v agy=%+v", spec, spec.Agy)
	}
	// Idle child was closed synchronously (AfterTurn == false).
	if last := child.lastReq(); last.Op != agy.OpClose || last.AfterTurn {
		t.Fatalf("old child last req = %+v, want synchronous OpClose", last)
	}
	if ownership == nil || ownership.From != oldConv || ownership.Conversation != newConv {
		t.Fatalf("ownership = %+v", ownership)
	}
	if _, err := os.Stat(stream.OpenedPath(oldConv)); !os.IsNotExist(err) {
		t.Fatalf("old child opening record still exists: %v", err)
	}
	if got := stream.OwnerOf(newConv); got.Conversation != leadConv {
		t.Fatalf("new child opening owner = %+v, want %s", got, leadConv)
	}

	// Register live replacement holder and verify checkChild finds it.
	_ = addFakeAgyHolder(t, proc, agyHome, dirB, newConv, "worker", 7201)
	if checked, err := e.checkChild("worker", leadConv); err != nil || checked != newConv {
		t.Fatalf("checkChild after child move = (%q, %v), want %q", checked, err, newConv)
	}

	// Non-git role & checklist carried over to dirB and cleaned from dirA.
	newPlace := mcp.Place{ConfigDir: agyHome, Dir: dirB}
	if got := role.Read(role.Dir(), newPlace, "worker"); got == nil || got.Role != "QA runner" {
		t.Fatalf("carried role = %+v", got)
	}
	if old := role.Read(role.Dir(), oldPlace, "worker"); old != nil {
		t.Errorf("old role was not removed: %+v", old)
	}
	if got := checklist.Read(checklist.Dir(), newPlace, "worker"); got == nil || len(got.Items) != 1 || got.Items[0].Text != "Run smoke suite" {
		t.Fatalf("carried checklist = %+v", got)
	}
	if old := checklist.Read(checklist.Dir(), oldPlace, "worker"); old != nil {
		t.Errorf("old checklist was not removed: %+v", old)
	}
}

func TestMoveAgyRefusalsAndOpenBeforeCloseFailure(t *testing.T) {
	const (
		leadConv    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		foreignConv = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		oldConv     = "11111111-2222-4333-8444-555555555555"
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainDir, wtDir := initGitWorktree(t, root)
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	symlinkToMain := filepath.Join(root, "link-main")
	if err := os.Symlink(mainDir, symlinkToMain); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projectRootsEnv, root)

	rt, err := os.MkdirTemp("/tmp", "agymvr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	agyHome := filepath.Join(t.TempDir(), ".gemini")
	if err := os.MkdirAll(agyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)
	t.Setenv(sessionsEnv, t.TempDir())

	_ = addFakeAgyHolder(t, proc, agyHome, mainDir, leadConv, "lead", 4100)
	_ = addFakeAgyHolder(t, proc, agyHome, mainDir, foreignConv, "stranger", 4105)
	worker := addFakeAgyHolder(t, proc, agyHome, mainDir, oldConv, "worker", 4200)
	if err := stream.KeepOpened(oldConv, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: leadConv},
		Session:      "worker",
		SessionID:    oldConv,
		Agent:        agy.Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}

	// Add a live Claude session to test non-agy refusal with EnterWorktree hint.
	claudeCfg := t.TempDir()
	writeFakeProcStat(t, proc, 5501, "claude", "7777")
	sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5501, name: "claude-work", start: "7777", sid: "99999999-1111-4222-8333-444444444444", cwd: mainDir})
	t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))

	e := &Executor{poll: 10 * time.Millisecond, soft: time.Second}
	mkProj := func(dir string) *action.Project {
		return &action.Project{Path: dir, Session: "worker", Contour: "personal", Launch: json.RawMessage(`{"agent":"agy"}`)}
	}

	// 1. Directory outside allowed project roots.
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r1", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Text: "go", Project: mkProj(outsideDir),
	}); err == nil {
		t.Error("expected error for directory outside roots")
	}

	// 2. Nonexistent directory inside roots.
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r2", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Text: "go", Project: mkProj(filepath.Join(root, "no-such-dir")),
	}); err == nil {
		t.Error("expected error for nonexistent directory")
	}

	// 3. Same directory (exact and via symlink).
	for _, same := range []string{mainDir, symlinkToMain} {
		if _, _, _, err := e.Move(context.Background(), action.Request{
			ID: "r3", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Text: "go", Project: mkProj(same),
		}); err == nil || !strings.Contains(err.Error(), "already working") {
			t.Errorf("same dir %s: err = %v, want 'already working'", same, err)
		}
	}

	// 4. Foreign child caller.
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r4", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Caller: foreignConv, Project: mkProj(wtDir),
	}); err == nil || !strings.Contains(err.Error(), "was not opened by the calling session") {
		t.Errorf("foreign caller: err = %v", err)
	}

	// 5. Busy child refused (in-flight turn never aborted silently).
	worker.mu.Lock()
	worker.state.Busy = true
	worker.mu.Unlock()
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r5", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Caller: leadConv, Project: mkProj(wtDir),
	}); err == nil || !strings.Contains(err.Error(), "middle of a turn") {
		t.Errorf("busy child move: err = %v", err)
	}
	worker.mu.Lock()
	worker.state.Busy = false
	worker.mu.Unlock()

	// 6. Claude target refused with EnterWorktree hint.
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r6", Kind: action.SessionMove, Target: "claude-work", Conversation: "99999999-1111-4222-8333-444444444444", Text: "go", Project: mkProj(wtDir),
	}); err == nil || !strings.Contains(err.Error(), "EnterWorktree") {
		t.Errorf("claude target move: err = %v, want EnterWorktree hint", err)
	}

	// 7. Open-before-close: when fork launcher fails, old holder stays untouched and gets no OpClose.
	_ = failLauncher(t, "acp session/fork failed")
	if _, _, _, err := e.Move(context.Background(), action.Request{
		ID: "r7", Kind: action.SessionMove, Target: "worker", Conversation: oldConv, Text: "continue in wt", Project: mkProj(wtDir),
	}); err == nil || !strings.Contains(err.Error(), "stays in") {
		t.Errorf("failed fork: err = %v, want stays-in error", err)
	}
	if last := worker.lastReq(); last.Op == agy.OpClose {
		t.Fatalf("old holder was closed despite failed fork: %+v", last)
	}
	if got := stream.OwnerOf(oldConv); got.Conversation != leadConv {
		t.Fatalf("old opening record was altered on failed move: %+v", got)
	}
}

func TestAgyResumeForkAndHelperOwnership(t *testing.T) {
	const (
		leadConv   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		closedConv = "22222222-3333-4444-8555-666666666666"
		forkedConv = "99999999-8888-4777-8666-555555555555"
	)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainDir, wtDir := initGitWorktree(t, root)
	t.Setenv(projectRootsEnv, root)

	rt, err := os.MkdirTemp("/tmp", "agyrf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	agyHome := filepath.Join(t.TempDir(), ".gemini")
	if err := os.MkdirAll(agyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)
	t.Setenv(sessionsEnv, t.TempDir())

	_ = addFakeAgyHolder(t, proc, agyHome, mainDir, leadConv, "lead", 4110)

	logPath := fakeLauncher(t, launcher.Report{
		Session:      "resumed-gem",
		Dir:          wtDir,
		Agent:        7301,
		Transport:    launcher.TransportStream,
		Conversation: forkedConv,
	})
	e := &Executor{}
	detail, sess, err := e.agyResume(context.Background(), action.Request{
		ID:      "res-fork-1",
		Kind:    action.SessionResume,
		Target:  "resumed-gem",
		Resume:  closedConv,
		Agent:   action.ResumeAgy,
		Fork:    true,
		Contour: "personal",
		Project: &action.Project{
			Path:     wtDir,
			Session:  "resumed-gem",
			Contour:  "personal",
			Parent:   "lead",
			OpenedBy: leadConv,
			Launch:   json.RawMessage(`{"agent":"agy","agyTransport":"tmux","intent":"map default ignored for helper"}`),
		},
	})
	if err != nil {
		t.Fatalf("agyResume fork failed: %v", err)
	}
	if sess != "resumed-gem" || !strings.Contains(detail, "forked") || !strings.Contains(detail, forkedConv) {
		t.Fatalf("agyResume fork = (%q, %q)", sess, detail)
	}
	spec := readLauncherSpec(t, logPath)
	if spec.Dir != wtDir || spec.Resume != closedConv || spec.IntentKey != "" ||
		spec.Agy == nil || !spec.Agy.Fork || spec.Agy.Transport != launcher.TransportStream ||
		spec.Agy.Mode != agy.ModeAuto || spec.Agy.Intent != "" ||
		spec.Agy.Owner == nil || spec.Agy.Owner.Conversation != leadConv {
		t.Fatalf("unexpected resume-fork launcher spec: %+v agy=%+v", spec, spec.Agy)
	}
	if got := stream.OwnerOf(forkedConv); got.Conversation != leadConv || got.Name != "lead" {
		t.Fatalf("opening record for forked resumed helper = %+v, want lead/%s", got, leadConv)
	}
}
