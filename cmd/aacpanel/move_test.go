package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type moveTestExec struct {
	mu          sync.Mutex
	children    map[string]struct{ owner, conv string }
	requests    []action.Request
	nextConv    string
	moveSession string
}

func (e *moveTestExec) Execute(_ context.Context, req action.Request) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req)
	return "ok", nil
}

func (e *moveTestExec) Open(_ context.Context, req action.Request) (string, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req)
	sess := req.Target
	if sess == "" && req.Project != nil {
		sess = req.Project.Session
	}
	return "resumed " + sess, sess, nil
}

func (e *moveTestExec) CheckChild(_ context.Context, target, caller string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.children[target]
	if !ok {
		return "", fmt.Errorf("there is no session %q", target)
	}
	if entry.owner == "" || entry.owner != caller {
		return "", fmt.Errorf("session %s was not opened by the calling session: only its own child can be closed, answered, converted or moved", target)
	}
	return entry.conv, nil
}

func (e *moveTestExec) StartHome(p *action.Project) (*action.AccountHome, error) {
	if p != nil && p.Account != nil {
		p.ConfigDir = filepath.Join("/var/lib/aacpanel/contours", p.Account.Contour, p.Account.Agent, "accounts", p.Account.Name)
	}
	return nil, nil
}

func (e *moveTestExec) Move(_ context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req)
	name := e.moveSession
	if name == "" {
		name = req.Target
	}
	var ownership *action.OwnerTransfer
	if e.nextConv != "" && req.Conversation != "" && e.nextConv != req.Conversation {
		ownership = &action.OwnerTransfer{From: req.Conversation, Name: name, Conversation: e.nextConv}
	}
	return fmt.Sprintf("moved %s to %s", name, req.Project.Path), name, ownership, nil
}

func (e *moveTestExec) last() action.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.requests) == 0 {
		return action.Request{}
	}
	return e.requests[len(e.requests)-1]
}

func (e *moveTestExec) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.requests)
}

func initTestWorktree(t *testing.T, mainDir, wtDir string) {
	t.Helper()
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	run(mainDir, "init", "-q", "-b", "main")
	run(mainDir, "config", "user.email", "test@example.com")
	run(mainDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(mainDir, "add", "README.md")
	run(mainDir, "commit", "-q", "-m", "init")
	run(mainDir, "worktree", "add", "-q", "-b", "wt-move", wtDir)
}

func TestSessionMoveSelfChildRefusalsAndConversationTransferPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	workWT := filepath.Join(sc.root, "work-app-wt")
	initTestWorktree(t, sc.workDir, workWT)
	if err := os.MkdirAll(sc.personalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()

	const (
		leadConv    = "10000000-0000-4000-8000-00000000c001"
		otherParent = "10000000-0000-4000-8000-00000000c002"
		workerConv  = "20000000-0000-4000-8000-00000000d001"
		movedConv1  = "20000000-0000-4000-8000-00000000d002"
		movedConv2  = "20000000-0000-4000-8000-00000000d003"
		claudeConv  = "20000000-0000-4000-8000-00000000d004"
		codexConv   = "20000000-0000-4000-8000-00000000d005"
		agyTmuxConv = "20000000-0000-4000-8000-00000000d006"
		pausedChild = "20000000-0000-4000-8000-00000000d007"
	)

	// Worker runs on account g2 (different from map binding g1) to prove move preserves its live account home.
	g2Home := filepath.Join("/var/lib/aacpanel/contours", "work", schema.AgentAgy, "accounts", "g2")

	ex := &moveTestExec{
		children: map[string]struct{ owner, conv string }{
			"worker": {owner: leadConv, conv: workerConv},
		},
		nextConv: movedConv1,
	}
	sc.srv.exec = startConvertExecServer(t, ex)

	sessions := []host.LiveSession{
		{Name: "lead", SessionID: leadConv, CWD: sc.workDir, Transport: "stream"},
		{Name: "other-parent", SessionID: otherParent, CWD: sc.workDir, Transport: "stream"},
		{Name: "worker", SessionID: workerConv, CWD: sc.workDir, Agent: schema.AgentAgy, AgyHome: g2Home, Transport: "stream", Parent: &host.SessionRef{Session: "lead"}},
		{Name: "claude-s", SessionID: claudeConv, CWD: sc.workDir, Transport: "stream"},
		{Name: "codex-1234", SessionID: codexConv, CWD: sc.workDir, Agent: schema.AgentCodex, Transport: "stream"},
		{Name: "gem-tmux", SessionID: agyTmuxConv, CWD: sc.workDir, Agent: schema.AgentAgy, AgyHome: g2Home, Transport: "tmux"},
	}
	rawSnap, err := json.Marshal(map[string]any{
		"at":       time.Now().Unix(),
		"bootId":   "boot-move",
		"sessions": sessions,
		"projects": map[string]any{"dirs": []map[string]any{{"path": workWT, "worktreeOf": sc.workDir}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc.srv.host = hostWith(t, string(rawSnap))

	// Seed session_living and a sleeping child owned by workerConv to prove MoveConversation + PassPauseOwners run.
	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	if _, err := sc.srv.db.KeepLiving(ctx, hostID, "boot-move", now, []store.LivingSession{
		{Conversation: workerConv, Session: "worker", ProjectID: sc.workProject, Project: "work-app", Contour: "work", ConfigDir: g2Home, CWD: sc.workDir, Transport: "stream", Agent: schema.AgentAgy, Parent: "lead", ParentConversation: leadConv},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.db.PutSessionPause(ctx, hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation:       pausedChild,
			Session:            "grandchild",
			ProjectID:          sc.workProject,
			Project:            "work-app",
			Contour:            "work",
			CWD:                sc.workDir,
			Transport:          "stream",
			Agent:              schema.AgentAgy,
			Parent:             "worker",
			ParentConversation: workerConv,
			OpenedBy:           workerConv,
		},
		Snapshot:  json.RawMessage(`{"session":"grandchild"}`),
		Sleeping:  true,
		CommandAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Refusal matrix.
	refusals := []struct {
		name   string
		body   string
		status int
		want   string
	}{
		{"outside map", `{"kind":"session.move","target":"","params":{"conversation":"` + workerConv + `","dir":"` + outsideDir + `","intent":"go"}}`, http.StatusBadRequest, "cannot be opened"},
		{"another project", `{"kind":"session.move","target":"","params":{"conversation":"` + workerConv + `","dir":"` + sc.personalDir + `","intent":"go"}}`, http.StatusBadRequest, "belongs to project"},
		{"same dir", `{"kind":"session.move","target":"","params":{"conversation":"` + workerConv + `","dir":"` + sc.workDir + `","intent":"go"}}`, http.StatusBadRequest, "already working"},
		{"claude session", `{"kind":"session.move","target":"","params":{"conversation":"` + claudeConv + `","dir":"` + workWT + `","intent":"go"}}`, http.StatusBadRequest, "EnterWorktree"},
		{"codex session", `{"kind":"session.move","target":"","params":{"conversation":"` + codexConv + `","dir":"` + workWT + `","intent":"go"}}`, http.StatusBadRequest, "only Gemini"},
		{"agy tmux session", `{"kind":"session.move","target":"","params":{"conversation":"` + agyTmuxConv + `","dir":"` + workWT + `","intent":"go"}}`, http.StatusBadRequest, "ACP holder"},
		{"self missing intent", `{"kind":"session.move","target":"","params":{"conversation":"` + workerConv + `","dir":"` + workWT + `"}}`, http.StatusBadRequest, "intent"},
		{"foreign child", `{"kind":"session.move","target":"worker","params":{"caller":"` + otherParent + `","conversation":"` + otherParent + `","dir":"` + workWT + `"}}`, http.StatusForbidden, "was not opened by"},
	}
	for _, tc := range refusals {
		w := post(t, sc.srv, tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: HTTP %d %q, want %d containing %q", tc.name, w.Code, w.Body.String(), tc.status, tc.want)
		}
	}
	if ex.count() != 0 {
		t.Fatalf("refused moves sent %d executor requests", ex.count())
	}

	// Self-move into worktree succeeds, preserves account g2, and transfers living + paused child ownership.
	w := post(t, sc.srv, `{"kind":"session.move","target":"","params":{"conversation":"`+workerConv+`","dir":"`+workWT+`","intent":"Continue in worktree"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("self-move = HTTP %d %s", w.Code, w.Body.String())
	}
	got := ex.last()
	if got.Kind != action.SessionMove || got.Target != "worker" || got.Conversation != workerConv ||
		got.Caller != "" || got.Text != "Continue in worktree" ||
		got.Project == nil || got.Project.Path != workWT || got.Project.Account == nil || got.Project.Account.Name != "g2" {
		t.Fatalf("unexpected self-move request: %+v proj=%+v", got, got.Project)
	}
	livingNew, err := sc.srv.db.LivingConversation(ctx, hostID, movedConv1)
	if err != nil || livingNew == nil {
		t.Fatalf("MoveConversation did not create living row for %s: %+v (%v)", movedConv1, livingNew, err)
	}
	pauses, err := sc.srv.db.SessionPauses(ctx, hostID)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := pauseConversation(pauses, pausedChild); !ok || p.ParentConversation != movedConv1 {
		t.Fatalf("PassPauseOwners did not move sleeping child to %s: %+v (%v)", movedConv1, p, ok)
	}

	// Parent child-move (without intent) verifies CheckChild and moves worker again.
	ex.mu.Lock()
	ex.nextConv = movedConv2
	ex.mu.Unlock()
	w = post(t, sc.srv, `{"kind":"session.move","target":"worker","params":{"caller":"`+leadConv+`","conversation":"`+leadConv+`","dir":"`+workWT+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("child-move = HTTP %d %s", w.Code, w.Body.String())
	}
	got = ex.last()
	if got.Kind != action.SessionMove || got.Target != "worker" || got.Conversation != workerConv ||
		got.Caller != leadConv || got.Text != "" || got.Project == nil || got.Project.Path != workWT {
		t.Fatalf("unexpected child-move request: %+v proj=%+v", got, got.Project)
	}
}

func TestSessionOpenResumeClosedAgySameAndDifferentDirPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	workWT := filepath.Join(sc.root, "work-app-wt")
	initTestWorktree(t, sc.workDir, workWT)
	if err := os.MkdirAll(sc.personalDir, 0o755); err != nil {
		t.Fatal(err)
	}

	const (
		leadConv   = "10000000-0000-4000-8000-00000000e001"
		closedAgy  = "30000000-0000-4000-8000-00000000f001"
		archiveAgy = "30000000-0000-4000-8000-00000000f002"
		archiveCdx = "30000000-0000-4000-8000-00000000f003"
		g1HomePath = "/var/lib/aacpanel/contours/work/agy/accounts/g1"
	)

	ex := &moveTestExec{}
	sc.srv.exec = startConvertExecServer(t, ex)

	rawSnap, err := json.Marshal(map[string]any{
		"at":       time.Now().Unix(),
		"bootId":   "boot-res",
		"sessions": []host.LiveSession{{Name: "lead", SessionID: leadConv, CWD: sc.workDir, Transport: "stream"}},
		"projects": map[string]any{"dirs": []map[string]any{{"path": workWT, "worktreeOf": sc.workDir}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc.srv.host = hostWith(t, string(rawSnap))

	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	if _, err := sc.srv.db.KeepLiving(ctx, hostID, "boot-res", now, []store.LivingSession{
		{Conversation: closedAgy, Session: "old-gem", ProjectID: sc.workProject, Project: "work-app", Contour: "work", ConfigDir: g1HomePath, CWD: sc.workDir, Transport: "stream", Agent: schema.AgentAgy},
	}); err != nil {
		t.Fatal(err)
	}
	// Mark closed in session_living (live = false) so it represents a closed conversation.
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE session_living SET live = false WHERE host_id = $1 AND conversation = $2`, hostID, closedAgy); err != nil {
		t.Fatal(err)
	}

	// 1. session_open(resume=<closedAgy>) with NO agent and NO dir auto-detects agy and resumes in place (Fork=false).
	w := post(t, sc.srv, `{"kind":"session.resume","target":"","params":{"session":"`+closedAgy+`","name":"","parent":"lead","openedBy":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("resume closed agy same dir = HTTP %d %s", w.Code, w.Body.String())
	}
	got := ex.last()
	if got.Kind != action.SessionResume || got.Agent != action.ResumeAgy || got.Resume != closedAgy || got.Fork ||
		got.Project == nil || got.Project.Path != sc.workDir || got.Project.OpenedBy != leadConv ||
		got.Project.Parent != "lead" || got.Project.Account == nil || got.Project.Account.Name != "g1" {
		t.Fatalf("same-dir agy resume request = %+v proj=%+v", got, got.Project)
	}

	// 2. session_open(resume=<closedAgy>, dir=<workWT>) forks into the worktree (Fork=true) with opener as parent.
	w = post(t, sc.srv, `{"kind":"session.resume","target":"wt-gem","params":{"session":"`+closedAgy+`","name":"wt-gem","path":"`+workWT+`","parent":"lead","openedBy":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("resume closed agy in worktree = HTTP %d %s", w.Code, w.Body.String())
	}
	got = ex.last()
	if got.Kind != action.SessionResume || got.Agent != action.ResumeAgy || got.Resume != closedAgy || !got.Fork ||
		got.ResumeAt != nil || got.Project == nil || got.Project.Path != workWT || got.Project.Session != "wt-gem" ||
		got.Project.OpenedBy != leadConv || got.Project.Parent != "lead" {
		t.Fatalf("forked agy resume request = %+v proj=%+v", got, got.Project)
	}

	// 3. session_open(resume=<closedAgy>, dir=<personalDir>) refuses another project.
	w = post(t, sc.srv, `{"kind":"session.resume","target":"","params":{"session":"`+closedAgy+`","name":"","path":"`+sc.personalDir+`","parent":"lead","openedBy":"`+leadConv+`"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "outside project") {
		t.Fatalf("cross-project agy resume = HTTP %d %q, want 400 outside project", w.Code, w.Body.String())
	}

	// 4. Archive-only closed agy conversation (not in session_living) auto-detects agy and forks when dir differs;
	// archive-only Codex thread is refused cleanly rather than treated as Claude.
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: archiveAgy, Agent: schema.AgentAgy, CWD: sc.workDir, Name: "arch-gem", Profile: "work"},
		{SessionID: archiveCdx, Agent: schema.AgentCodex, CWD: sc.workDir, Name: "arch-cdx", Profile: "work"},
	}}}).path)
	w = post(t, sc.srv, `{"kind":"session.resume","target":"","params":{"session":"`+archiveAgy+`","name":"","path":"`+workWT+`","parent":"lead","openedBy":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("archive-only agy fork resume = HTTP %d %s", w.Code, w.Body.String())
	}
	got = ex.last()
	if got.Kind != action.SessionResume || got.Agent != action.ResumeAgy || got.Resume != archiveAgy || !got.Fork ||
		got.Project == nil || got.Project.Path != workWT || got.Project.OpenedBy != leadConv {
		t.Fatalf("archive-only agy fork request = %+v proj=%+v", got, got.Project)
	}
	w = post(t, sc.srv, `{"kind":"session.resume","target":"","params":{"session":"`+archiveCdx+`","name":"","parent":"lead","openedBy":"`+leadConv+`"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Codex thread") {
		t.Fatalf("archive-only codex resume without agent = HTTP %d %q, want 400 Codex thread", w.Code, w.Body.String())
	}
}
