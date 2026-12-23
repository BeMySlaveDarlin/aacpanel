package executor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

func readLauncherSpec(t *testing.T, logPath string) launcher.Spec {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 {
		t.Fatalf("launcher log has no spec payload: %q", string(raw))
	}
	var spec launcher.Spec
	if err := json.Unmarshal([]byte(lines[1]), &spec); err != nil {
		t.Fatalf("parse launcher spec %q: %v", lines[1], err)
	}
	return spec
}

func TestConvertClaudeToCodex(t *testing.T) {
	const (
		leadConv    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childConv   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		handoffText = "Continue from the handoff “Sprint 1”: read it with handoff_read key=sprint-1, then take its next step."
	)

	srv, e, p := onCodexContour(t)
	claudeCfg := p.ConfigDir
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)

	// Set up a live Claude stream session "demo" in p.Path with role, checklist,
	// parent, opener, and a child Codex thread + owned record.
	f := onTheStream(t, false)
	procFS(t, fakeProc{
		pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
		args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
		env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg, "AACP_PARENT=lead"},
	})
	t.Setenv(sessionsEnv, "")
	sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
	f.mu.Lock()
	f.state.Said = true
	f.mu.Unlock()
	signals := withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})
	prevSend := e.sendSignal
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		err := prevSend(pid, sig)
		if pid == 5001 && err != nil {
			_ = os.RemoveAll(filepath.Join(os.Getenv("AACP_PROC"), "5001"))
			_ = os.Remove(stream.StatePath(streamSID))
		}
		return err
	}
	_ = signals

	// Seed role and checklist under Claude's configDir.
	oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
	if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Lead backend engineer", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "demo", SessionID: streamSID, PID: 5001},
		[]checklist.Item{{Text: "Migrate auth", Status: checklist.Active}}, "waiting on review", time.Now()); err != nil {
		t.Fatal(err)
	}
	// Seed opener of the Claude session and a child owned by it.
	if err := stream.KeepOwner("process-5001-5555", stream.SessionOwner{Name: "lead", Conversation: leadConv}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
		t.Fatal(err)
	}
	// Also open a Codex child thread standing under "demo".
	_, childCodexName, err := open(t, e, &action.Project{
		Path: p.Path, Session: "helper", ConfigDir: claudeCfg, Parent: "demo",
		Launch: json.RawMessage(`{"agent":"codex"}`),
	}, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}

	req := action.Request{
		ID:           "conv-1",
		Kind:         action.SessionConvert,
		Target:       "demo",
		Conversation: streamSID,
		Project: &action.Project{
			Path:      p.Path,
			Session:   "demo",
			ConfigDir: claudeCfg,
			Parent:    "lead",
			Launch:    json.RawMessage(`{"agent":"codex","codexModel":"gpt-5.5","intent":` + convertJSON(t, handoffText) + `}`),
		},
	}
	detail, newName, ownership, err := e.Convert(context.Background(), req)
	if err != nil {
		t.Fatalf("Convert Claude->Codex failed: %v", err)
	}
	if !strings.HasPrefix(newName, "codex-") {
		t.Fatalf("expected new codex session name, got %q (%s)", newName, detail)
	}
	// Old Claude stream holder received OpClose.
	if asked := f.asked(); len(asked) != 1 || asked[0].Op != stream.OpClose {
		t.Errorf("old Claude stream holder was asked %+v, expected OpClose", asked)
	}
	// New Codex thread exists with title "demo", model from launch, parent "lead", and handoff turn.
	threads := e.codex.Find(newName)
	if len(threads) != 1 {
		t.Fatalf("new Codex thread %q not found: %+v", newName, threads)
	}
	newThread := threads[0]
	if names := srv.Calls("thread/name/set"); len(names) == 0 || !strings.Contains(string(names[len(names)-1]), `"demo"`) {
		t.Errorf("new Codex thread was not titled demo: %s", names)
	}
	settings, err := newThread.Link.RestartSettings(newThread.ID)
	if err != nil || settings.Parent != "lead" {
		t.Errorf("new Codex parent = %+v (%v), want lead", settings, err)
	}
	if got := stream.OwnerOf(newThread.ID); got.Conversation != leadConv || got.Name != "lead" {
		t.Errorf("new Codex opener = %+v, want lead/%s", got, leadConv)
	}
	turns := srv.Calls("turn/start")
	// Signed as the launcher signs the first message of a claude or Gemini target.
	if len(turns) == 0 || turnText(t, turns[len(turns)-1]) != action.PanelMessage(action.PanelSessionNote, handoffText) {
		t.Errorf("new Codex first turn did not receive the handoff intent in the panel's envelope: %s", turns)
	}
	// Role carried to Codex home and removed from old Claude configDir.
	newPlace := codexPlace(newThread)
	gotRole := role.Read(role.Dir(), newPlace, newName)
	if gotRole == nil || gotRole.Role != "Lead backend engineer" {
		t.Fatalf("role was not carried to Codex: %+v", gotRole)
	}
	if old := role.Read(role.Dir(), oldPlace, "demo"); old != nil {
		t.Errorf("old Claude role was not removed: %+v", old)
	}
	// Checklist carried to codex-<threadID>.json and removed from old Claude configDir.
	gotList := checklist.ReadThread(checklist.Dir(), newThread.ID)
	if gotList == nil || len(gotList.Items) != 1 || gotList.Items[0].Text != "Migrate auth" || gotList.Note != "waiting on review" {
		t.Fatalf("checklist was not carried to Codex thread: %+v", gotList)
	}
	if old := checklist.Read(checklist.Dir(), oldPlace, "demo"); old != nil {
		t.Errorf("old Claude checklist was not removed: %+v", old)
	}
	// Child opening record transferred and visual parent of Codex child updated.
	if ownership == nil || ownership.From != streamSID || ownership.Conversation != newThread.ID || ownership.Name != newName {
		t.Fatalf("ownership transfer = %+v, want from=%s to=%s/%s", ownership, streamSID, newName, newThread.ID)
	}
	if got := stream.OwnerOf(childConv); got.Conversation != newThread.ID || got.Name != newName {
		t.Errorf("child opener = %+v, want %s/%s", got, newName, newThread.ID)
	}
	if childThreads := e.codex.Find(childCodexName); len(childThreads) == 1 {
		if st, err := childThreads[0].Link.RestartSettings(childThreads[0].ID); err != nil || st.Parent != newName {
			t.Errorf("Codex child parent = %+v (%v), want %s", st, err, newName)
		}
	}
}

func TestConvertCodexToGemini(t *testing.T) {
	const (
		leadConv    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childConv   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		newAgySID   = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		handoffText = "Continue from the handoff “API rewrite”: read it with handoff_read key=api-rewrite, then take its next step."
	)

	srv, e, p := onCodexContour(t)
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	agyHome := filepath.Join(t.TempDir(), "acme")
	if err := os.MkdirAll(agyHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)

	// Open a live Codex thread titled "shop" with parent "lead".
	_, codexName, err := open(t, e, &action.Project{
		Path: p.Path, Session: "shop", ConfigDir: p.ConfigDir, Parent: "lead",
		Launch: json.RawMessage(`{"agent":"codex"}`),
	}, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	th := e.codex.Find(codexName)[0]
	// Seed opener, child, role, and thread checklist.
	if err := stream.KeepOwner(th.ID, stream.SessionOwner{Name: "lead", Conversation: leadConv}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: codexName, Conversation: th.ID}); err != nil {
		t.Fatal(err)
	}
	_, childCodexName, err := open(t, e, &action.Project{
		Path: p.Path, Session: "worker", ConfigDir: p.ConfigDir, Parent: codexName,
		Launch: json.RawMessage(`{"agent":"codex"}`),
	}, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	oldPlace := codexPlace(th)
	if _, err := role.Keep(role.Dir(), oldPlace, codexName, "Payments reviewer", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: codexName, SessionID: th.ID, Codex: true},
		[]checklist.Item{{Text: "Verify webhooks", Status: checklist.Pending}}, "from codex", time.Now()); err != nil {
		t.Fatal(err)
	}

	log := fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newAgySID, Agent: 7101, Transport: launcher.TransportStream})
	req := action.Request{
		ID:           "conv-2",
		Kind:         action.SessionConvert,
		Target:       codexName,
		Conversation: th.ID,
		Project: &action.Project{
			Path:    p.Path,
			Session: "shop",
			Contour: "acme",
			Parent:  "lead",
			Launch:  json.RawMessage(`{"agent":"agy","agyModel":"gemini-4-pro","intent":` + convertJSON(t, handoffText) + `}`),
		},
	}
	_, newName, ownership, err := e.Convert(context.Background(), req)
	if err != nil {
		t.Fatalf("Convert Codex->Gemini failed: %v", err)
	}
	if newName != "shop" {
		t.Fatalf("newName = %q, want shop", newName)
	}
	if len(srv.Calls("thread/unsubscribe")) == 0 {
		t.Error("old Codex thread was not unsubscribed/closed")
	}
	spec := readLauncherSpec(t, log)
	if spec.Session != "shop" || spec.Parent != "lead" || spec.IntentKey != "" ||
		spec.Agy == nil || spec.Agy.Home != agyHome || spec.Agy.Model != "gemini-4-pro" || spec.Agy.Intent != handoffText {
		t.Fatalf("agy launch spec mismatch: %+v agy=%+v", spec, spec.Agy)
	}
	// Opener preserved for the new Agy helper session.
	if got := stream.OwnerOf(newAgySID); got.Conversation != leadConv || got.Name != "lead" {
		t.Errorf("new Agy opener = %+v, want lead/%s", got, leadConv)
	}
	// Role carried to Agy home under "shop" and removed from Codex home.
	newPlace := mcp.Place{ConfigDir: agyHome, Dir: p.Path}
	if got := role.Read(role.Dir(), newPlace, "shop"); got == nil || got.Role != "Payments reviewer" {
		t.Fatalf("role was not carried to Gemini: %+v", got)
	}
	if old := role.Read(role.Dir(), oldPlace, codexName); old != nil {
		t.Errorf("old Codex role was not removed: %+v", old)
	}
	// Checklist carried from codex-<threadID>.json to Agy home under "shop" and old file removed.
	if got := checklist.Read(checklist.Dir(), newPlace, "shop"); got == nil || len(got.Items) != 1 || got.Items[0].Text != "Verify webhooks" || got.Note != "from codex" {
		t.Fatalf("checklist was not carried to Gemini: %+v", got)
	}
	if old := checklist.ReadThread(checklist.Dir(), th.ID); old != nil {
		t.Errorf("old Codex thread checklist was not removed: %+v", old)
	}
	// Child ownership & visual parent moved from codexName to "shop".
	if ownership == nil || ownership.From != th.ID || ownership.Conversation != newAgySID || ownership.Name != "shop" {
		t.Fatalf("ownership = %+v", ownership)
	}
	if got := stream.OwnerOf(childConv); got.Conversation != newAgySID || got.Name != "shop" {
		t.Errorf("child opener = %+v, want shop/%s", got, newAgySID)
	}
	if childThreads := e.codex.Find(childCodexName); len(childThreads) == 1 {
		if st, err := childThreads[0].Link.RestartSettings(childThreads[0].ID); err != nil || st.Parent != "shop" {
			t.Errorf("Codex child parent = %+v (%v), want shop", st, err)
		}
	}
}

func TestConvertGeminiToClaude(t *testing.T) {
	const (
		leadConv     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childConv    = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
		newClaudeSID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
		handoffText  = "Continue from the handoff “Frontend pass”: read it with handoff_read key=frontend-pass, then take its next step."
	)

	f := startFakeAgyHolder(t, testAgySID, "shop")
	root, dir := launchDir(t, "shop")
	t.Setenv(projectRootsEnv, root)
	claudeCfg := t.TempDir()
	// Make directory trusted for Claude so openClaude proceeds cleanly.
	t.Setenv(registry.HomeEnv, t.TempDir())
	t.Setenv(registry.RegistryEnv, "")

	f.mu.Lock()
	f.state.Summary.CWD = dir
	f.state.Summary.Parent = "lead"
	f.mu.Unlock()
	f.writeSummary()

	oldPlace := mcp.Place{ConfigDir: f.home, Dir: dir}
	if _, err := role.Keep(role.Dir(), oldPlace, "shop", "UI polish owner", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "shop", SessionID: testAgySID, Agy: true},
		[]checklist.Item{{Text: "Check mobile drawer", Status: checklist.Done}}, "all green", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner(testAgySID, stream.SessionOwner{Name: "lead", Conversation: leadConv}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: "shop", Conversation: testAgySID}); err != nil {
		t.Fatal(err)
	}

	log := fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newClaudeSID, Agent: 7201, Transport: launcher.TransportStream})
	writeFakeProcStat(t, f.proc, 7201, "claude", "99999")
	e, _ := newTest(t, "")

	req := action.Request{
		ID:           "conv-3",
		Kind:         action.SessionConvert,
		Target:       "shop",
		Conversation: testAgySID,
		Project: &action.Project{
			Path:      dir,
			Session:   "shop",
			ConfigDir: claudeCfg,
			Parent:    "lead",
			Launch:    json.RawMessage(`{"agent":"claude","model":"opus","intent":` + convertJSON(t, handoffText) + `}`),
		},
	}
	_, newName, ownership, err := e.Convert(context.Background(), req)
	if err != nil {
		t.Fatalf("Convert Gemini->Claude failed: %v", err)
	}
	if newName != "shop" {
		t.Fatalf("newName = %q, want shop", newName)
	}
	// Old Agy holder received OpClose.
	f.mu.Lock()
	gotClose := len(f.reqs) > 0 && f.reqs[len(f.reqs)-1].Op == agy.OpClose
	f.mu.Unlock()
	if !gotClose {
		t.Errorf("old Gemini holder did not receive OpClose: %+v", f.reqs)
	}
	// New Claude session launched with target configDir, parent, no IntentKey override, and handoff intent.
	spec := readLauncherSpec(t, log)
	if spec.Session != "shop" || spec.ConfigDir != claudeCfg || spec.Parent != "lead" || spec.IntentKey != "" {
		t.Fatalf("Claude launch spec mismatch: %+v", spec)
	}
	var launchMap map[string]any
	if err := json.Unmarshal(spec.Launch, &launchMap); err != nil || launchMap["intent"] != handoffText || launchMap["model"] != "opus" {
		t.Fatalf("Claude launch payload lost intent or model: %s", spec.Launch)
	}
	// Opener preserved for the new Claude helper session.
	if got := stream.OwnerOf("process-7201-99999"); got.Conversation != leadConv || got.Name != "lead" {
		t.Errorf("new Claude opener = %+v, want lead/%s", got, leadConv)
	}
	// Role carried to Claude configDir and removed from Agy home.
	newPlace := mcp.Place{ConfigDir: claudeCfg, Dir: dir}
	if got := role.Read(role.Dir(), newPlace, "shop"); got == nil || got.Role != "UI polish owner" {
		t.Fatalf("role was not carried to Claude: %+v", got)
	}
	if old := role.Read(role.Dir(), oldPlace, "shop"); old != nil {
		t.Errorf("old Gemini role was not removed: %+v", old)
	}
	// Checklist carried to Claude configDir and removed from Agy home.
	if got := checklist.Read(checklist.Dir(), newPlace, "shop"); got == nil || len(got.Items) != 1 || got.Items[0].Text != "Check mobile drawer" || got.Note != "all green" {
		t.Fatalf("checklist was not carried to Claude: %+v", got)
	}
	if old := checklist.Read(checklist.Dir(), oldPlace, "shop"); old != nil {
		t.Errorf("old Gemini checklist was not removed: %+v", old)
	}
	// Child ownership transferred.
	if ownership == nil || ownership.From != testAgySID || ownership.Conversation != newClaudeSID || ownership.Name != "shop" {
		t.Fatalf("ownership = %+v", ownership)
	}
	if got := stream.OwnerOf(childConv); got.Conversation != newClaudeSID || got.Name != "shop" {
		t.Errorf("child opener = %+v, want shop/%s", got, newClaudeSID)
	}
}

func TestConvertRefusesBeforeClosingOldSession(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "shop")
	root, dir := launchDir(t, "shop")
	t.Setenv(projectRootsEnv, root)
	f.mu.Lock()
	f.state.Summary.CWD = dir
	f.mu.Unlock()
	f.writeSummary()

	oldPlace := mcp.Place{ConfigDir: f.home, Dir: dir}
	if _, err := role.Keep(role.Dir(), oldPlace, "shop", "Keep me intact", "person", time.Now()); err != nil {
		t.Fatal(err)
	}
	e, _ := newTest(t, "")

	t.Run("same agent", func(t *testing.T) {
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "bad-same", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{
				Path: dir, Session: "shop", ConfigDir: f.home,
				Account: &action.AccountRef{Contour: "acme", Agent: schema.AgentAgy, Name: "g1"},
				Launch:  json.RawMessage(`{"agent":"agy"}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "already runs agy") {
			t.Fatalf("expected same-agent refusal, got %v", err)
		}
	})

	t.Run("target agent not served", func(t *testing.T) {
		t.Setenv(registry.AgentsEnv, schema.AgentAgy)
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "bad-served", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{Path: dir, Session: "shop", ConfigDir: t.TempDir(), Launch: json.RawMessage(`{"agent":"claude"}`)},
		})
		if err == nil || !strings.Contains(err.Error(), "not among the agents") {
			t.Fatalf("expected unserved refusal, got %v", err)
		}
	})

	t.Run("wrong conversation", func(t *testing.T) {
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "bad-conv", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID2,
			Project: &action.Project{Path: dir, Session: "shop", ConfigDir: t.TempDir(), Launch: json.RawMessage(`{"agent":"claude"}`)},
		})
		if err == nil || !strings.Contains(err.Error(), "runs conversation") {
			t.Fatalf("expected conversation mismatch refusal, got %v", err)
		}
	})

	f.mu.Lock()
	reqs := len(f.reqs)
	f.mu.Unlock()
	if reqs != 0 {
		t.Fatalf("old session was contacted/closed despite refusal: %+v", f.reqs)
	}
	if got := role.Read(role.Dir(), oldPlace, "shop"); got == nil || got.Role != "Keep me intact" {
		t.Fatalf("old role was modified after refused conversion: %+v", got)
	}
}

func TestConvertOpenFailureKeepsOldSessionAlive(t *testing.T) {
	t.Run("Claude to Codex thread start fails", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
		if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Stay alive", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "demo", SessionID: streamSID, PID: 5001},
			[]checklist.Item{{Text: "Keep task", Status: checklist.Active}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}

		srv.Refuse("thread/start")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "fail-cx", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","intent":"Continue"}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("expected failure leaving old session open, got %v", err)
		}
		if asked := f.asked(); len(asked) != 0 {
			t.Errorf("old Claude stream holder was closed despite open failure: %+v", asked)
		}
		if got := role.Read(role.Dir(), oldPlace, "demo"); got == nil || got.Role != "Stay alive" {
			t.Errorf("old Claude role lost on failed open: %+v", got)
		}
		if got := checklist.Read(checklist.Dir(), oldPlace, "demo"); got == nil || len(got.Items) != 1 {
			t.Errorf("old Claude checklist lost on failed open: %+v", got)
		}
	})

	t.Run("Claude to Codex closes incomplete unheld thread", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})

		// Plan mode triggers thread/settings/update before l.hold; refusing it
		// leaves an incomplete unheld codex thread that Convert must close.
		srv.Refuse("thread/settings/update")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "fail-cx-incomplete", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","codexModel":"gpt-5.5","codexPermissionMode":"plan"}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("expected failure on incomplete codex thread, got %v", err)
		}
		if len(srv.Calls("thread/unsubscribe")) == 0 {
			t.Errorf("incomplete unheld codex thread was not closed")
		}
		if asked := f.asked(); len(asked) != 0 {
			t.Errorf("old Claude session was closed after incomplete codex start: %+v", asked)
		}
	})

	t.Run("Codex to Gemini launcher fails", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		agyHome := filepath.Join(t.TempDir(), "acme")
		if err := os.MkdirAll(agyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(registry.AgyHomesEnv, agyHome)

		_, codexName, err := open(t, e, &action.Project{
			Path: p.Path, Session: "shop", ConfigDir: p.ConfigDir,
			Launch: json.RawMessage(`{"agent":"codex"}`),
		}, `{"agent":"codex"}`)
		if err != nil {
			t.Fatal(err)
		}
		th := e.codex.Find(codexName)[0]
		oldPlace := codexPlace(th)
		if _, err := role.Keep(role.Dir(), oldPlace, codexName, "Keep codex", "person", time.Now()); err != nil {
			t.Fatal(err)
		}

		failLauncher(t, "agy auth expired")
		_, _, _, err = e.Convert(context.Background(), action.Request{
			ID: "fail-agy", Kind: action.SessionConvert, Target: codexName, Conversation: th.ID,
			Project: &action.Project{
				Path: p.Path, Session: "shop", Contour: "acme",
				Launch: json.RawMessage(`{"agent":"agy"}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("expected failure leaving codex open, got %v", err)
		}
		if len(srv.Calls("thread/unsubscribe")) != 0 {
			t.Errorf("old Codex thread was closed despite Gemini launch failure")
		}
		if got := role.Read(role.Dir(), oldPlace, codexName); got == nil || got.Role != "Keep codex" {
			t.Errorf("old Codex role lost on failed open: %+v", got)
		}
	})

	t.Run("Gemini to Claude launcher fails", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "shop")
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		t.Setenv(registry.HomeEnv, t.TempDir())
		t.Setenv(registry.RegistryEnv, "")
		f.mu.Lock()
		f.state.Summary.CWD = dir
		f.mu.Unlock()
		f.writeSummary()

		oldPlace := mcp.Place{ConfigDir: f.home, Dir: dir}
		if _, err := role.Keep(role.Dir(), oldPlace, "shop", "Keep gemini", "person", time.Now()); err != nil {
			t.Fatal(err)
		}

		failLauncher(t, "claude failed to start")
		e, _ := newTest(t, "")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "fail-cl", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{
				Path: dir, Session: "shop", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"claude"}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("expected failure leaving gemini open, got %v", err)
		}
		f.mu.Lock()
		reqs := len(f.reqs)
		f.mu.Unlock()
		if reqs != 0 {
			t.Errorf("old Gemini holder was closed despite Claude launch failure: %+v", f.reqs)
		}
		if got := role.Read(role.Dir(), oldPlace, "shop"); got == nil || got.Role != "Keep gemini" {
			t.Errorf("old Gemini role lost on failed open: %+v", got)
		}
	})
}

func TestConvertLiveReplacementErrorSucceedsWithWarnings(t *testing.T) {
	const (
		leadConv     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childConv    = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		newAgySID    = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		newClaudeSID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	)

	t.Run("Codex thread naming fails on held thread", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})
		oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
		if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Carry despite name error", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "demo", SessionID: streamSID, PID: 5001},
			[]checklist.Item{{Text: "Survive", Status: checklist.Active}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: "demo", Conversation: streamSID}); err != nil {
			t.Fatal(err)
		}

		srv.Refuse("thread/name/set")
		detail, newName, ownership, err := e.Convert(context.Background(), action.Request{
			ID: "warn-cx", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex"}`),
			},
		})
		if err != nil {
			t.Fatalf("live codex replacement with thread/name/set failure should succeed with warning, got err: %v", err)
		}
		if !strings.Contains(detail, "WARNING:") || !strings.Contains(detail, "thread was not named") {
			t.Errorf("detail missing thread/name/set warning: %s", detail)
		}
		if asked := f.asked(); len(asked) != 1 || asked[0].Op != stream.OpClose {
			t.Errorf("old Claude was not closed after live codex replacement: %+v", asked)
		}
		th := e.codex.Find(newName)[0]
		if got := role.Read(role.Dir(), codexPlace(th), newName); got == nil || got.Role != "Carry despite name error" {
			t.Errorf("role not carried on live codex replacement: %+v", got)
		}
		if got := checklist.ReadThread(checklist.Dir(), th.ID); got == nil || len(got.Items) != 1 {
			t.Errorf("checklist not carried on live codex replacement: %+v", got)
		}
		if ownership == nil || ownership.Conversation != th.ID || stream.OwnerOf(childConv).Conversation != th.ID {
			t.Errorf("ownership not transferred on live codex replacement: %+v", ownership)
		}
	})

	t.Run("Gemini keepAgyOwner fails on live replacement", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		agyHome := filepath.Join(t.TempDir(), "acme")
		if err := os.MkdirAll(agyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(registry.AgyHomesEnv, agyHome)

		_, codexName, err := open(t, e, &action.Project{
			Path: p.Path, Session: "shop", ConfigDir: p.ConfigDir,
			Launch: json.RawMessage(`{"agent":"codex"}`),
		}, `{"agent":"codex"}`)
		if err != nil {
			t.Fatal(err)
		}
		th := e.codex.Find(codexName)[0]
		if err := stream.KeepOwner(th.ID, stream.SessionOwner{Name: "lead", Conversation: leadConv}); err != nil {
			t.Fatal(err)
		}
		if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: codexName, Conversation: th.ID}); err != nil {
			t.Fatal(err)
		}
		oldPlace := codexPlace(th)
		if _, err := role.Keep(role.Dir(), oldPlace, codexName, "Carry despite owner error", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: codexName, SessionID: th.ID, Codex: true},
			[]checklist.Item{{Text: "Survive agy", Status: checklist.Pending}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		// Placing a directory at OpenedPath(newAgySID) forces keepAgyOwner to fail
		// after the Gemini replacement is already live, while PassOwners on childConv succeeds.
		if err := os.MkdirAll(stream.OpenedPath(newAgySID), 0o700); err != nil {
			t.Fatal(err)
		}
		fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newAgySID, Agent: 7301, Transport: launcher.TransportStream})

		detail, newName, ownership, err := e.Convert(context.Background(), action.Request{
			ID: "warn-agy", Kind: action.SessionConvert, Target: codexName, Conversation: th.ID,
			Project: &action.Project{
				Path: p.Path, Session: "shop", Contour: "acme",
				Launch: json.RawMessage(`{"agent":"agy"}`),
			},
		})
		if err != nil {
			t.Fatalf("live Gemini replacement with keepAgyOwner failure should succeed with warning, got err: %v", err)
		}
		if !strings.Contains(detail, "WARNING:") || !strings.Contains(detail, "opening session was not recorded") {
			t.Errorf("detail missing keepAgyOwner warning: %s", detail)
		}
		if len(srv.Calls("thread/unsubscribe")) == 0 {
			t.Errorf("old Codex thread was not closed after live Gemini replacement")
		}
		newPlace := mcp.Place{ConfigDir: agyHome, Dir: p.Path}
		if got := role.Read(role.Dir(), newPlace, newName); got == nil || got.Role != "Carry despite owner error" {
			t.Errorf("pre-written role lost on live Gemini replacement: %+v", got)
		}
		if got := checklist.Read(checklist.Dir(), newPlace, newName); got == nil || len(got.Items) != 1 {
			t.Errorf("checklist not carried on live Gemini replacement: %+v", got)
		}
		if ownership == nil || ownership.Conversation != newAgySID || stream.OwnerOf(childConv).Conversation != newAgySID {
			t.Errorf("ownership not transferred on live Gemini replacement: %+v", ownership)
		}
	})

	t.Run("Claude keepOwner fails on live replacement", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "shop")
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		t.Setenv(registry.HomeEnv, t.TempDir())
		t.Setenv(registry.RegistryEnv, "")
		f.mu.Lock()
		f.state.Summary.CWD = dir
		f.mu.Unlock()
		f.writeSummary()

		oldPlace := mcp.Place{ConfigDir: f.home, Dir: dir}
		if _, err := role.Keep(role.Dir(), oldPlace, "shop", "Carry despite claude owner error", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "shop", SessionID: testAgySID, Agy: true},
			[]checklist.Item{{Text: "Survive claude", Status: checklist.Pending}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := stream.KeepOwner(testAgySID, stream.SessionOwner{Name: "lead", Conversation: leadConv}); err != nil {
			t.Fatal(err)
		}
		if err := stream.KeepOwner(childConv, stream.SessionOwner{Name: "shop", Conversation: testAgySID}); err != nil {
			t.Fatal(err)
		}
		// Omitting fake /proc/7401/stat makes keepOwner fail after Claude is live.
		fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newClaudeSID, Agent: 7401, Transport: launcher.TransportStream})
		e, _ := newTest(t, "")

		detail, newName, ownership, err := e.Convert(context.Background(), action.Request{
			ID: "warn-cl", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{
				Path: dir, Session: "shop", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"claude"}`),
			},
		})
		if err != nil {
			t.Fatalf("live Claude replacement with keepOwner failure should succeed with warning, got err: %v", err)
		}
		if !strings.Contains(detail, "WARNING:") || !strings.Contains(detail, "opening session was not recorded") {
			t.Errorf("detail missing keepOwner warning: %s", detail)
		}
		newPlace := mcp.Place{ConfigDir: claudeCfg, Dir: dir}
		if got := role.Read(role.Dir(), newPlace, newName); got == nil || got.Role != "Carry despite claude owner error" {
			t.Errorf("pre-written role lost on live Claude replacement: %+v", got)
		}
		if got := checklist.Read(checklist.Dir(), newPlace, newName); got == nil || len(got.Items) != 1 {
			t.Errorf("checklist not carried on live Claude replacement: %+v", got)
		}
		if ownership == nil || ownership.Conversation != newClaudeSID || stream.OwnerOf(childConv).Conversation != newClaudeSID {
			t.Errorf("ownership not transferred on live Claude replacement: %+v", ownership)
		}
	})
}

func TestConvertForcesStreamOrDaemonTransport(t *testing.T) {
	t.Run("Claude target forces stream over tmux", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "shop")
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		t.Setenv(registry.HomeEnv, t.TempDir())
		t.Setenv(registry.RegistryEnv, "")
		f.mu.Lock()
		f.state.Summary.CWD = dir
		f.mu.Unlock()
		f.writeSummary()

		log := fakeLauncher(t, launcher.Report{Session: "shop", Conversation: "ffffffff-ffff-4fff-8fff-ffffffffffff", Agent: 7501, Transport: launcher.TransportStream})
		e, _ := newTest(t, "")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "tr-cl", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{
				Path: dir, Session: "shop", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"claude","transport":"tmux","intent":"Continue"}`),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		spec := readLauncherSpec(t, log)
		var launchMap map[string]any
		if err := json.Unmarshal(spec.Launch, &launchMap); err != nil || launchMap["transport"] != launcher.TransportStream || launchMap["intent"] != "Continue" {
			t.Fatalf("Claude target did not force stream transport: %s", spec.Launch)
		}
		if spec.ReplaceConversation != testAgySID {
			t.Errorf("ReplaceConversation = %q, want %s", spec.ReplaceConversation, testAgySID)
		}
	})

	t.Run("Gemini target forces stream over tmux without opener", func(t *testing.T) {
		_, e, p := onCodexContour(t)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		agyHome := filepath.Join(t.TempDir(), "acme")
		if err := os.MkdirAll(agyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(registry.AgyHomesEnv, agyHome)

		_, codexName, err := open(t, e, &action.Project{
			Path: p.Path, Session: "shop", ConfigDir: p.ConfigDir,
			Launch: json.RawMessage(`{"agent":"codex"}`),
		}, `{"agent":"codex"}`)
		if err != nil {
			t.Fatal(err)
		}
		th := e.codex.Find(codexName)[0]
		log := fakeLauncher(t, launcher.Report{Session: "shop", Conversation: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", Agent: 7502, Transport: launcher.TransportStream})
		_, _, _, err = e.Convert(context.Background(), action.Request{
			ID: "tr-agy", Kind: action.SessionConvert, Target: codexName, Conversation: th.ID,
			Project: &action.Project{
				Path: p.Path, Session: "shop", Contour: "acme",
				Launch: json.RawMessage(`{"agent":"agy","agyTransport":"tmux","intent":"Continue"}`),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		spec := readLauncherSpec(t, log)
		if spec.Agy == nil || spec.Agy.Transport != launcher.TransportStream || spec.Agy.Intent != "Continue" {
			t.Fatalf("Gemini target did not force stream transport: %+v", spec.Agy)
		}
		if spec.ReplaceConversation != th.ID {
			t.Errorf("ReplaceConversation = %q, want %s", spec.ReplaceConversation, th.ID)
		}
	})

	t.Run("Codex target forces daemon over tmux without opener", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})

		// Fail launcher so any accidental tmux Codex start would fail the test.
		failLauncher(t, "codex conversion must not launch tmux")
		_, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "tr-cx", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","codexTransport":"tmux","intent":"Continue in daemon"}`),
			},
		})
		if err != nil {
			t.Fatalf("Codex target should force daemon over tmux: %v", err)
		}
		if !strings.HasPrefix(newName, "codex-") {
			t.Fatalf("newName = %q, want codex-*", newName)
		}
		turns := srv.Calls("turn/start")
		if len(turns) == 0 || !strings.Contains(string(turns[len(turns)-1]), "Continue in daemon") {
			t.Errorf("daemon codex thread did not receive handoff turn: %s", turns)
		}
	})
}

func TestConvertPreservesExistingTargetRole(t *testing.T) {
	setup := func(t *testing.T) (*fakeAgyHolder, string, string, mcp.Place, mcp.Place) {
		t.Helper()
		f := startFakeAgyHolder(t, testAgySID, "shop")
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		t.Setenv(registry.HomeEnv, t.TempDir())
		t.Setenv(registry.RegistryEnv, "")
		f.mu.Lock()
		f.state.Summary.CWD = dir
		f.mu.Unlock()
		f.writeSummary()

		oldPlace := mcp.Place{ConfigDir: f.home, Dir: dir}
		targetPlace := mcp.Place{ConfigDir: claudeCfg, Dir: dir}
		if _, err := role.Keep(role.Dir(), oldPlace, "shop", "Converted role", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := role.Keep(role.Dir(), targetPlace, "shop", "Earlier Claude role", "opener lead", time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		return f, dir, claudeCfg, oldPlace, targetPlace
	}

	t.Run("restored on open failure", func(t *testing.T) {
		_, dir, claudeCfg, oldPlace, targetPlace := setup(t)
		failLauncher(t, "boom")
		e, _ := newTest(t, "")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "role-fail", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{Path: dir, Session: "shop", ConfigDir: claudeCfg, Launch: json.RawMessage(`{"agent":"claude"}`)},
		})
		if err == nil {
			t.Fatal("expected open failure")
		}
		if got := role.Read(role.Dir(), targetPlace, "shop"); got == nil || got.Role != "Earlier Claude role" || got.By != "opener lead" {
			t.Fatalf("existing target role was destroyed on open failure: %+v", got)
		}
		if got := role.Read(role.Dir(), oldPlace, "shop"); got == nil || got.Role != "Converted role" {
			t.Fatalf("source role was lost on open failure: %+v", got)
		}
	})

	t.Run("restored on name change", func(t *testing.T) {
		_, dir, claudeCfg, oldPlace, targetPlace := setup(t)
		fakeLauncher(t, launcher.Report{Session: "shop-2", Conversation: "ffffffff-ffff-4fff-8fff-ffffffffffff", Agent: 7601, Transport: launcher.TransportStream})
		e, _ := newTest(t, "")
		_, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "role-rename", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{Path: dir, Session: "shop", ConfigDir: claudeCfg, Launch: json.RawMessage(`{"agent":"claude"}`)},
		})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if newName != "shop-2" {
			t.Fatalf("newName = %q, want shop-2", newName)
		}
		if got := role.Read(role.Dir(), targetPlace, "shop"); got == nil || got.Role != "Earlier Claude role" || got.By != "opener lead" {
			t.Fatalf("existing target role at shop was destroyed on name change: %+v", got)
		}
		if got := role.Read(role.Dir(), targetPlace, "shop-2"); got == nil || got.Role != "Converted role" {
			t.Fatalf("converted role was not written to shop-2: %+v", got)
		}
		if got := role.Read(role.Dir(), oldPlace, "shop"); got != nil {
			t.Errorf("old role under Gemini was not removed: %+v", got)
		}
	})
}

func TestConvertCodexFirstMessageRetryAndRollback(t *testing.T) {
	prevBackoff := convertIntentBackoff
	convertIntentBackoff = time.Millisecond
	t.Cleanup(func() { convertIntentBackoff = prevBackoff })

	const handoffText = "Continue from the handoff “Retry”: read it with handoff_read key=retry-1, then take its next step."

	t.Run("retries and succeeds when turn start recovers", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})
		oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
		if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Retry role", "person", time.Now()); err != nil {
			t.Fatal(err)
		}

		// Initial turn/start and first retry fail; second retry succeeds.
		srv.RefuseTimes("turn/start", 2)
		detail, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "cx-retry-ok", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","intent":` + convertJSON(t, handoffText) + `}`),
			},
		})
		if err != nil {
			t.Fatalf("expected Codex intent retry to succeed, got %v", err)
		}
		if !strings.HasPrefix(newName, "codex-") || !strings.Contains(detail, "opening message:") {
			t.Errorf("unexpected result: name=%q detail=%q", newName, detail)
		}
		if calls := srv.Calls("turn/start"); len(calls) != 3 {
			t.Errorf("turn/start calls = %d, want 3 (initial + 2 retries)", len(calls))
		} else if got := turnText(t, calls[2]); got != action.PanelMessage(action.PanelSessionNote, handoffText) {
			t.Errorf("the retried first message went as %q, not in the panel's envelope", got)
		}
		if len(srv.Calls("thread/unsubscribe")) != 0 {
			t.Errorf("recovered codex thread should not have been closed")
		}
		if asked := f.asked(); len(asked) != 1 || asked[0].Op != stream.OpClose {
			t.Errorf("old Claude was not closed after recovered codex intent: %+v", asked)
		}
		th := e.codex.Find(newName)[0]
		if got := role.Read(role.Dir(), codexPlace(th), newName); got == nil || got.Role != "Retry role" {
			t.Errorf("role not carried after codex intent retry: %+v", got)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("superseded mark was not cleared after successful close")
		}
	})

	t.Run("exhausted retries close incomplete thread and keep old session", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
		if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Keep untouched", "person", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: oldPlace, Name: "demo", SessionID: streamSID, PID: 5001},
			[]checklist.Item{{Text: "Still mine", Status: checklist.Active}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}

		srv.Refuse("turn/start")
		_, _, _, err := e.Convert(context.Background(), action.Request{
			ID: "cx-retry-fail", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","intent":` + convertJSON(t, handoffText) + `}`),
			},
		})
		if err == nil || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("expected failed open keeping old session alive, got %v", err)
		}
		if calls := srv.Calls("turn/start"); len(calls) != 1+convertIntentRetries {
			t.Errorf("turn/start calls = %d, want %d", len(calls), 1+convertIntentRetries)
		}
		if len(srv.Calls("thread/unsubscribe")) == 0 {
			t.Errorf("incomplete codex thread was not closed after intent retries failed")
		}
		if asked := f.asked(); len(asked) != 0 {
			t.Errorf("old Claude session was closed despite codex intent failure: %+v", asked)
		}
		if got := role.Read(role.Dir(), oldPlace, "demo"); got == nil || got.Role != "Keep untouched" {
			t.Errorf("old Claude role lost after codex intent failure: %+v", got)
		}
		if got := checklist.Read(checklist.Dir(), oldPlace, "demo"); got == nil || len(got.Items) != 1 {
			t.Errorf("old Claude checklist lost after codex intent failure: %+v", got)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("old session should not be marked superseded when open failed")
		}
	})

	t.Run("timed out turn start that landed stops retrying with one turn", func(t *testing.T) {
		prevWait := codex.CallWait
		codex.CallWait = 120 * time.Millisecond
		t.Cleanup(func() { codex.CallWait = prevWait })

		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, "")
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		withSignals(t, e, map[int]bool{5001: true}, map[int]int{5001: 1})
		oldPlace := mcp.Place{ConfigDir: claudeCfg, Dir: p.Path}
		if _, err := role.Keep(role.Dir(), oldPlace, "demo", "Timeout role", "person", time.Now()); err != nil {
			t.Fatal(err)
		}

		// Daemon starts and records the turn, but drops the RPC reply so our call times out.
		srv.DropReplyOnce("turn/start")
		detail, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "cx-timeout-landed", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{
				Path: p.Path, Session: "demo", ConfigDir: claudeCfg,
				Launch: json.RawMessage(`{"agent":"codex","intent":` + convertJSON(t, handoffText) + `}`),
			},
		})
		if err != nil {
			t.Fatalf("expected landed timed-out turn/start to succeed without retrying, got %v", err)
		}
		if !strings.HasPrefix(newName, "codex-") || !strings.Contains(detail, "opening message:") {
			t.Errorf("unexpected result: name=%q detail=%q", newName, detail)
		}
		if calls := srv.Calls("turn/start"); len(calls) != 1 {
			t.Errorf("turn/start calls = %d, want 1", len(calls))
		}
		if calls := srv.Calls("turn/steer"); len(calls) != 0 {
			t.Errorf("turn/steer calls = %d, want 0 (handoff sent twice)", len(calls))
		}
		th := e.codex.Find(newName)[0]
		if turns := srv.Turns(th.ID); turns != 1 {
			t.Errorf("daemon recorded %d turns on %s, want 1", turns, th.ID)
		}
		if len(srv.Calls("thread/turns/list")) == 0 {
			t.Errorf("expected thread/turns/list check before retrying")
		}
		if asked := f.asked(); len(asked) != 1 || asked[0].Op != stream.OpClose {
			t.Errorf("old Claude was not closed after landed turn: %+v", asked)
		}
		if got := role.Read(role.Dir(), codexPlace(th), newName); got == nil || got.Role != "Timeout role" {
			t.Errorf("role not carried after landed turn: %+v", got)
		}

		// Even once the first turn has already completed (thread back to idle),
		// deliverCodexIntent must detect the landed turn and not start a second turn.
		srv.Set(th.ID, "idle")
		if err := deliverCodexIntent(context.Background(), th.Link, th.ID, handoffText); err != nil {
			t.Fatalf("deliverCodexIntent after completed first turn failed: %v", err)
		}
		if calls := srv.Calls("turn/start"); len(calls) != 1 {
			t.Errorf("turn/start calls after completed first turn = %d, want 1", len(calls))
		}
		if turns := srv.Turns(th.ID); turns != 1 {
			t.Errorf("daemon turns after completed first turn = %d, want 1", turns)
		}
	})
}

func TestConvertCloseEscalationAndSupersededRouting(t *testing.T) {
	const (
		newAgySID    = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		newClaudeSID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
		childConv    = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	)

	t.Run("gentle close fails and escalates to kill inside Convert", func(t *testing.T) {
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		agyHome := filepath.Join(t.TempDir(), "acme")
		if err := os.MkdirAll(agyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(registry.AgyHomesEnv, agyHome)
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		_ = onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: dir, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "shop", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "shop", start: "5555", sid: streamSID, cwd: dir})

		e, _ := newTest(t, "")
		e.soft = 40 * time.Millisecond
		e.poll = 5 * time.Millisecond
		alive := true
		var gotSigs []syscall.Signal
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			if pid != 5001 {
				return syscall.ESRCH
			}
			if sig == 0 {
				if alive {
					return nil
				}
				return syscall.ESRCH
			}
			gotSigs = append(gotSigs, sig)
			// Ignore SIGTERM; only SIGKILL ends the stuck process.
			if sig == syscall.SIGKILL {
				alive = false
			}
			return nil
		}

		fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newAgySID, Agent: 7701, Transport: launcher.TransportStream})
		detail, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "esc-kill", Kind: action.SessionConvert, Target: "shop", Conversation: streamSID,
			Project: &action.Project{Path: dir, Session: "shop", Contour: "acme", Launch: json.RawMessage(`{"agent":"agy"}`)},
		})
		if err != nil {
			t.Fatalf("Convert should succeed after escalating failed close to kill, got %v", err)
		}
		if newName != "shop" || !strings.Contains(detail, "escalated to kill") {
			t.Errorf("unexpected escalation detail: name=%q detail=%q", newName, detail)
		}
		if len(gotSigs) < 2 || gotSigs[0] != syscall.SIGTERM || gotSigs[len(gotSigs)-1] != syscall.SIGKILL {
			t.Errorf("signals = %v, want SIGTERM then SIGKILL escalation", gotSigs)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("superseded mark should be cleared once escalated kill succeeds")
		}
	})

	t.Run("stuck old Claude after failed close+kill keeps replacement reachable by name and old killable by conversation", func(t *testing.T) {
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		agyHome := filepath.Join(t.TempDir(), "acme")
		if err := os.MkdirAll(agyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(registry.AgyHomesEnv, agyHome)
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		_ = onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: dir, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "shop", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "shop", start: "5555", sid: streamSID, cwd: dir})

		// Launch a fake live Gemini replacement holder under the SAME name "shop"
		// after Convert opens it and fails to close the old Claude session.
		proc := os.Getenv("AACP_PROC")
		fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newAgySID, Agent: 7702, Transport: launcher.TransportStream})

		e, _ := newTest(t, "")
		e.soft = 30 * time.Millisecond
		e.poll = 5 * time.Millisecond
		allowKill := false
		alive := true
		var killedPIDs []int
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			if pid != 5001 {
				return syscall.ESRCH
			}
			if sig == 0 {
				if alive {
					return nil
				}
				return syscall.ESRCH
			}
			if sig == syscall.SIGKILL {
				if !allowKill {
					return syscall.EPERM
				}
				killedPIDs = append(killedPIDs, pid)
				alive = false
				return nil
			}
			return nil
		}

		_, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "stuck-cl", Kind: action.SessionConvert, Target: "shop", Conversation: streamSID,
			Project: &action.Project{Path: dir, Session: "shop", Contour: "acme", Launch: json.RawMessage(`{"agent":"agy"}`)},
		})
		if err == nil || newName != "shop" {
			t.Fatalf("expected failed close with live replacement shop, got name=%q err=%v", newName, err)
		}
		if !isSupersededProcess(streamSID, 5001) {
			t.Fatalf("old Claude conversation should remain marked superseded")
		}
		repAgy := addFakeAgyHolder(t, proc, agyHome, dir, newAgySID, "shop", 7702)

		// Name-addressed send, role, and child letter all reach the live Gemini replacement.
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "send-rep", Kind: action.SessionSend, Target: "shop", Text: "hello replacement",
		}); err != nil {
			t.Fatalf("name-addressed send failed while old session stuck: %v", err)
		}
		repAgy.mu.Lock()
		gotSend := len(repAgy.reqs) > 0 && repAgy.reqs[len(repAgy.reqs)-1].Op == agy.OpSend
		repAgy.mu.Unlock()
		if !gotSend {
			t.Errorf("send did not reach Gemini replacement: %+v", repAgy.reqs)
		}

		roleText := "Updated replacement role"
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "role-rep", Kind: action.SessionRole, Target: "shop", Role: &roleText,
		}); err != nil {
			t.Fatalf("name-addressed role failed while old session stuck: %v", err)
		}
		if got := role.Read(role.Dir(), mcp.Place{ConfigDir: agyHome, Dir: dir}, "shop"); got == nil || got.Role != roleText {
			t.Errorf("role update did not land on Gemini replacement: %+v", got)
		}

		_ = addFakeAgyHolder(t, proc, agyHome, dir, childConv, "child", 7703)
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "letter-rep", Kind: action.SessionLetter, Target: "shop", From: childConv, Text: "child report",
		}); err != nil {
			t.Fatalf("name-addressed letter failed while old session stuck: %v", err)
		}
		repAgy.mu.Lock()
		gotLetter := len(repAgy.reqs) > 0 && repAgy.reqs[len(repAgy.reqs)-1].Op == agy.OpLetter
		repAgy.mu.Unlock()
		if !gotLetter {
			t.Errorf("letter did not reach Gemini replacement: %+v", repAgy.reqs)
		}

		// Conversation-addressed kill reaches the stuck OLD Claude session without
		// touching the Gemini replacement.
		allowKill = true
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "kill-old", Kind: action.SessionKill, Target: "shop", Conversation: streamSID,
		}); err != nil {
			t.Fatalf("conversation-addressed kill of stuck old Claude failed: %v", err)
		}
		if len(killedPIDs) != 1 || killedPIDs[0] != 5001 {
			t.Errorf("killedPIDs = %v, want [5001]", killedPIDs)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("superseded mark should be cleared once old Claude is killed")
		}
		repAgy.mu.Lock()
		for _, r := range repAgy.reqs {
			if r.Op == agy.OpClose {
				t.Errorf("replacement Gemini received OpClose when killing old Claude")
			}
		}
		repAgy.mu.Unlock()
	})

	t.Run("stuck old Gemini after failed close+kill keeps Claude replacement reachable and old Gemini killable", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "shop")
		root, dir := launchDir(t, "shop")
		t.Setenv(projectRootsEnv, root)
		claudeCfg := t.TempDir()
		t.Setenv(registry.HomeEnv, t.TempDir())
		t.Setenv(registry.RegistryEnv, "")
		// Give the fake holder a real non-ancestor PID so /proc/<pid> exists for
		// agy.List() while e.signal allows SIGKILL (not self/ancestor).
		dummyHolder := exec.Command("sleep", "60")
		if err := dummyHolder.Start(); err != nil {
			t.Fatal(err)
		}
		holderPID := dummyHolder.Process.Pid
		t.Cleanup(func() {
			_ = dummyHolder.Process.Kill()
			_ = dummyHolder.Wait()
		})
		writeFakeProcStat(t, f.proc, holderPID, "aacpanel-exec", "12340")
		f.mu.Lock()
		f.holder = holderPID
		f.state.Summary.Holder = holderPID
		f.state.Summary.CWD = dir
		f.onClose = func(agy.Request) {}
		f.mu.Unlock()
		f.writeSummary()

		fakeLauncher(t, launcher.Report{Session: "shop", Conversation: newClaudeSID, Agent: 7801, Transport: launcher.TransportStream})

		e, _ := newTest(t, "")
		e.soft = 30 * time.Millisecond
		e.poll = 5 * time.Millisecond
		allowKill := false
		alive := map[int]bool{holderPID: true, 4201: true}
		var killed []int
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			if sig == 0 {
				if alive[pid] {
					return nil
				}
				return syscall.ESRCH
			}
			if sig == syscall.SIGKILL {
				if !allowKill {
					return syscall.EPERM
				}
				killed = append(killed, pid)
				alive[pid] = false
				return nil
			}
			return nil
		}

		_, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "stuck-agy", Kind: action.SessionConvert, Target: "shop", Conversation: testAgySID,
			Project: &action.Project{Path: dir, Session: "shop", ConfigDir: claudeCfg, Launch: json.RawMessage(`{"agent":"claude"}`)},
		})
		if err == nil || newName != "shop" {
			t.Fatalf("expected failed close with live Claude replacement shop, got name=%q err=%v", newName, err)
		}

		// Stand up the live Claude stream replacement under the SAME name "shop"
		// in the same runtime and proc directories as the stuck Gemini holder.
		writeFakeProcStat(t, f.proc, 7801, "claude", "88888")
		if err := os.WriteFile(filepath.Join(f.proc, "7801", "cmdline"),
			[]byte("claude\x00-p\x00--input-format\x00stream-json\x00-n\x00shop\x00--session-id\x00"+newClaudeSID+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.proc, "7801", "environ"),
			[]byte("CLAUDE_CONFIG_DIR="+claudeCfg+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir, filepath.Join(f.proc, "7801", "cwd")); err != nil {
			t.Fatal(err)
		}
		t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 7801, name: "shop", start: "88888", sid: newClaudeSID, cwd: dir})
		repState, _ := json.Marshal(stream.Summary{Protocol: stream.Protocol, SessionID: newClaudeSID, PID: 7801, Holder: os.Getpid()})
		if err := os.WriteFile(stream.StatePath(newClaudeSID), repState, 0o600); err != nil {
			t.Fatal(err)
		}
		repClaude := listenFakeClaudeHolder(t, newClaudeSID, 7801)

		// Name-addressed send reaches new Claude replacement without ErrSessionAmbiguous.
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "send-cl-rep", Kind: action.SessionSend, Target: "shop", Text: "hello claude replacement",
		}); err != nil {
			t.Fatalf("name-addressed send to Claude replacement failed while old Gemini stuck: %v", err)
		}
		if asked := repClaude.asked(); len(asked) != 1 || asked[0].Op != stream.OpSend {
			t.Errorf("send did not reach Claude replacement: %+v", asked)
		}

		// Conversation-addressed kill reaches stuck old Gemini holder and clears superseded.
		allowKill = true
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "kill-old-agy", Kind: action.SessionKill, Target: "shop", Conversation: testAgySID,
		}); err != nil {
			t.Fatalf("conversation-addressed kill of stuck old Gemini failed: %v", err)
		}
		if len(killed) != 2 {
			t.Errorf("killed PIDs = %v, want child 4201 and holder %d", killed, holderPID)
		}
		if _, err := os.Stat(stream.SupersededPath(testAgySID)); !os.IsNotExist(err) {
			t.Errorf("superseded mark should be cleared once old Gemini is killed")
		}
	})

	t.Run("stuck old Claude after failed close+kill keeps titled Codex replacement reachable by name", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		claudeCfg := p.ConfigDir
		t.Setenv("XDG_STATE_HOME", t.TempDir())

		f := onTheStream(t, false)
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID, cwd: p.Path})
		e.soft = 30 * time.Millisecond
		e.poll = 5 * time.Millisecond
		allowKill := false
		alive := true
		var killedPIDs []int
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			if pid != 5001 {
				return syscall.ESRCH
			}
			if sig == 0 {
				if alive {
					return nil
				}
				return syscall.ESRCH
			}
			if sig == syscall.SIGKILL {
				if !allowKill {
					return syscall.EPERM
				}
				killedPIDs = append(killedPIDs, pid)
				alive = false
				return nil
			}
			return nil
		}

		_, newName, _, err := e.Convert(context.Background(), action.Request{
			ID: "stuck-cl-codex", Kind: action.SessionConvert, Target: "demo", Conversation: streamSID,
			Project: &action.Project{Path: p.Path, Session: "demo", Contour: "acme", Launch: json.RawMessage(`{"agent":"codex","intent":"Continue"}`)},
		})
		if err == nil || newName == "" {
			t.Fatalf("expected failed close with live Codex replacement, got name=%q err=%v", newName, err)
		}

		// Name-addressed send by the kept title "demo" must reach the Codex
		// replacement rather than falling through to the stuck old Claude session.
		beforeCalls := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer"))
		beforeOld := len(f.asked())
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "send-codex-rep", Kind: action.SessionSend, Target: "demo", Text: "hello codex replacement",
		}); err != nil {
			t.Fatalf("name-addressed send to titled Codex replacement failed: %v", err)
		}
		if got := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer")); got != beforeCalls+1 {
			t.Errorf("Codex turn/start+turn/steer calls = %d, want %d (send did not reach Codex replacement)", got, beforeCalls+1)
		}
		if asked := f.asked()[beforeOld:]; len(asked) != 0 {
			t.Errorf("stuck old Claude holder received requests %+v, want none", asked)
		}

		allowKill = true
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "kill-old-cl-codex", Kind: action.SessionKill, Target: "demo", Conversation: streamSID,
		}); err != nil {
			t.Fatalf("conversation-addressed kill of stuck old Claude failed: %v", err)
		}
		if len(killedPIDs) != 1 || killedPIDs[0] != 5001 {
			t.Errorf("killedPIDs = %v, want [5001]", killedPIDs)
		}
	})
}

func TestStopByConversationNeverFallsBackToName(t *testing.T) {
	const deadConv = "99999999-9999-4999-8999-999999999999"

	t.Run("kill and close with non-live conversation leave same-name Gemini untouched", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "shop")
		e, _ := newTest(t, "")
		var signaled []int
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			signaled = append(signaled, pid)
			return nil
		}

		for _, kind := range []action.Kind{action.SessionKill, action.SessionClose} {
			detail, err := e.Execute(context.Background(), action.Request{
				ID: "stop-" + string(kind), Kind: kind, Target: "shop", Conversation: deadConv,
			})
			if err != nil {
				t.Fatalf("%s of non-live conversation returned error: %v", kind, err)
			}
			if !strings.Contains(detail, "not running") || !strings.Contains(detail, deadConv) {
				t.Errorf("%s detail = %q, want %q and 'not running'", kind, detail, deadConv)
			}
		}
		if len(signaled) != 0 {
			t.Errorf("signals went to same-name Gemini replacement: %v", signaled)
		}
		f.mu.Lock()
		for _, r := range f.reqs {
			if r.Op == agy.OpClose {
				t.Errorf("same-name Gemini replacement received OpClose")
			}
		}
		f.mu.Unlock()
	})

	t.Run("kill and close with non-live conversation leave same-name Claude untouched", func(t *testing.T) {
		f := onTheStream(t, false)
		e, _ := newTest(t, "")
		var signaled []int
		e.sendSignal = func(pid int, sig syscall.Signal) error {
			signaled = append(signaled, pid)
			return nil
		}

		for _, kind := range []action.Kind{action.SessionKill, action.SessionClose} {
			detail, err := e.Execute(context.Background(), action.Request{
				ID: "stop-cl-" + string(kind), Kind: kind, Target: "demo", Conversation: deadConv,
			})
			if err != nil {
				t.Fatalf("%s of non-live conversation returned error: %v", kind, err)
			}
			if !strings.Contains(detail, "not running") || !strings.Contains(detail, deadConv) {
				t.Errorf("%s detail = %q, want %q and 'not running'", kind, detail, deadConv)
			}
		}
		if len(signaled) != 0 {
			t.Errorf("signals went to same-name Claude session: %v", signaled)
		}
		if asked := f.asked(); len(asked) != 0 {
			t.Errorf("same-name Claude holder received requests: %+v", asked)
		}
	})

	t.Run("failing lookup returns error instead of not running", func(t *testing.T) {
		_ = startFakeAgyHolder(t, testAgySID, "shop")
		e, _ := newTest(t, "")

		// Point AACP_SESSIONS at a regular file so allLiveSessions fails with ENOTDIR.
		notDir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(sessionsEnv, notDir)
		for _, kind := range []action.Kind{action.SessionKill, action.SessionClose} {
			if detail, err := e.Execute(context.Background(), action.Request{
				ID: "fail-sess-" + string(kind), Kind: kind, Target: "shop", Conversation: deadConv,
			}); err == nil {
				t.Fatalf("%s with failing allLiveSessions returned nil (detail=%q), want error", kind, detail)
			}
		}

		// Point AACP_PROC at a regular file so procDir scan fails.
		t.Setenv(sessionsEnv, t.TempDir())
		t.Setenv("AACP_PROC", notDir)
		for _, kind := range []action.Kind{action.SessionKill, action.SessionClose} {
			if detail, err := e.Execute(context.Background(), action.Request{
				ID: "fail-proc-" + string(kind), Kind: kind, Target: "shop", Conversation: deadConv,
			}); err == nil {
				t.Fatalf("%s with failing /proc scan returned nil (detail=%q), want error", kind, detail)
			}
		}
	})

	t.Run("frozen Claude stream is found and thawed by conversation beside same-name Gemini", func(t *testing.T) {
		s := newFreezeScene(t)
		if err := s.act(action.SessionFreeze); err != nil {
			t.Fatal(err)
		}
		// Stand a live Gemini replacement under the same name "demo" while Claude is frozen & superseded.
		if err := markSupersededProcess(streamSID, 5001); err != nil {
			t.Fatal(err)
		}
		repAgy := addFakeAgyHolder(t, procDir(), t.TempDir(), "/opt/x", testAgySID, "demo", 7755)
		signals := withSignals(t, s.e, map[int]bool{5001: true}, map[int]int{5001: 1})

		if _, err := s.e.Execute(context.Background(), action.Request{
			ID: "kill-frozen", Kind: action.SessionKill, Target: "demo", Conversation: streamSID,
		}); err != nil {
			t.Fatalf("kill of frozen superseded Claude failed: %v", err)
		}
		if len(signals.sent) == 0 || !strings.Contains(strings.Join(signals.sent, ","), "5001:killed") {
			t.Errorf("signals = %v, want 5001:killed", signals.sent)
		}
		if frozen, err := frozenGroup(s.dir); err != nil || frozen {
			t.Errorf("frozen Claude cgroup was not thawed before kill: frozen=%t err=%v", frozen, err)
		}
		repAgy.mu.Lock()
		for _, r := range repAgy.reqs {
			if r.Op == agy.OpClose {
				t.Errorf("same-name Gemini replacement received OpClose when killing frozen Claude")
			}
		}
		repAgy.mu.Unlock()
	})
}

func TestCloseByNameStopsOldRowNotCodexReplacement(t *testing.T) {
	for _, stopKind := range []action.Kind{action.SessionClose, action.SessionKill} {
		t.Run("Claude to Codex "+string(stopKind), func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			claudeCfg := p.ConfigDir
			t.Setenv("XDG_STATE_HOME", t.TempDir())

			f := onTheStream(t, false)
			procFS(t, fakeProc{
				pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
				args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "lead", "--session-id", streamSID},
				env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
			})
			t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
			sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{pid: 5001, name: "lead", start: "5555", sid: streamSID, cwd: p.Path})
			e.soft = 30 * time.Millisecond
			e.poll = 5 * time.Millisecond
			allowStop := false
			alive := true
			var gotSigs []syscall.Signal
			e.sendSignal = func(pid int, sig syscall.Signal) error {
				if pid != 5001 {
					return syscall.ESRCH
				}
				if sig == 0 {
					if alive {
						return nil
					}
					return syscall.ESRCH
				}
				if !allowStop {
					if sig == syscall.SIGKILL {
						return syscall.EPERM
					}
					return nil
				}
				gotSigs = append(gotSigs, sig)
				alive = false
				return nil
			}

			_, newName, _, err := e.Convert(context.Background(), action.Request{
				ID: "conv-cl-cx", Kind: action.SessionConvert, Target: "lead", Conversation: streamSID,
				Project: &action.Project{Path: p.Path, Session: "lead", Contour: "acme", Launch: json.RawMessage(`{"agent":"codex","intent":"Continue"}`)},
			})
			if err == nil || newName == "" {
				t.Fatalf("expected failed close leaving old Claude alive beside Codex %q, got err=%v", newName, err)
			}
			codexID := e.codex.Find(newName)[0].ID

			// Sending to "lead" still routes to the Codex replacement.
			beforeCodex := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer"))
			beforeOld := len(f.asked())
			if _, err := e.Execute(context.Background(), action.Request{
				ID: "send-lead", Kind: action.SessionSend, Target: "lead", Text: "hello codex",
			}); err != nil {
				t.Fatalf("send to lead failed: %v", err)
			}
			if got := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer")); got != beforeCodex+1 {
				t.Errorf("Codex turn calls = %d, want %d", got, beforeCodex+1)
			}
			if extra := f.asked()[beforeOld:]; len(extra) != 0 {
				t.Errorf("old Claude received send requests: %+v", extra)
			}

			// Close or kill on "lead" by name (no conversation) stops the old Claude
			// row and leaves the titled Codex replacement untouched.
			allowStop = true
			beforeClose := len(f.asked())
			if _, err := e.Execute(context.Background(), action.Request{
				ID: "stop-lead", Kind: stopKind, Target: "lead",
			}); err != nil {
				t.Fatalf("%s lead by name failed: %v", stopKind, err)
			}
			if !srv.Subscribed(codexID) || len(srv.Calls("thread/unsubscribe")) != 0 {
				t.Errorf("Codex replacement %s was closed instead of old Claude (unsub=%d)", codexID, len(srv.Calls("thread/unsubscribe")))
			}
			if stopKind == action.SessionClose {
				extra := f.asked()[beforeClose:]
				if len(extra) == 0 || extra[len(extra)-1].Op != stream.OpClose {
					t.Errorf("old Claude holder did not receive OpClose: %+v", extra)
				}
			} else if len(gotSigs) == 0 || gotSigs[len(gotSigs)-1] != syscall.SIGKILL {
				t.Errorf("old Claude signals = %v, want SIGKILL", gotSigs)
			}
		})

		t.Run("Gemini to Codex "+string(stopKind), func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			rt, err := os.MkdirTemp("/tmp", "agyex")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(rt) })
			t.Setenv("XDG_RUNTIME_DIR", rt)
			proc := t.TempDir()
			t.Setenv("AACP_PROC", proc)

			dummyHolder := exec.Command("sleep", "60")
			if err := dummyHolder.Start(); err != nil {
				t.Fatal(err)
			}
			holderPID := dummyHolder.Process.Pid
			t.Cleanup(func() {
				_ = dummyHolder.Process.Kill()
				_ = dummyHolder.Wait()
			})
			agyHome := t.TempDir()
			f := addFakeAgyHolder(t, proc, agyHome, p.Path, testAgySID, "lead", 4201)
			writeFakeProcStat(t, proc, holderPID, "aacpanel-exec", "12340")
			f.mu.Lock()
			f.holder = holderPID
			f.state.Summary.Holder = holderPID
			f.onClose = func(agy.Request) {}
			f.mu.Unlock()
			f.writeSummary()

			e.soft = 30 * time.Millisecond
			e.poll = 5 * time.Millisecond
			allowKill := false
			alive := map[int]bool{holderPID: true, 4201: true}
			var killed []int
			e.sendSignal = func(pid int, sig syscall.Signal) error {
				if sig == 0 {
					if alive[pid] {
						return nil
					}
					return syscall.ESRCH
				}
				if sig == syscall.SIGKILL {
					if !allowKill {
						return syscall.EPERM
					}
					killed = append(killed, pid)
					alive[pid] = false
					return nil
				}
				return nil
			}

			_, newName, _, err := e.Convert(context.Background(), action.Request{
				ID: "conv-agy-cx", Kind: action.SessionConvert, Target: "lead", Conversation: testAgySID,
				Project: &action.Project{Path: p.Path, Session: "lead", Contour: "acme", Launch: json.RawMessage(`{"agent":"codex","intent":"Continue"}`)},
			})
			if err == nil || newName == "" {
				t.Fatalf("expected failed close leaving old Gemini alive beside Codex %q, got err=%v", newName, err)
			}
			codexID := e.codex.Find(newName)[0].ID

			// Sending to "lead" still routes to the Codex replacement.
			beforeCodex := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer"))
			f.mu.Lock()
			beforeAgyReqs := len(f.reqs)
			f.mu.Unlock()
			if _, err := e.Execute(context.Background(), action.Request{
				ID: "send-lead-agy", Kind: action.SessionSend, Target: "lead", Text: "hello codex",
			}); err != nil {
				t.Fatalf("send to lead failed: %v", err)
			}
			if got := len(srv.Calls("turn/start")) + len(srv.Calls("turn/steer")); got != beforeCodex+1 {
				t.Errorf("Codex turn calls = %d, want %d", got, beforeCodex+1)
			}
			f.mu.Lock()
			extraReqs := append([]agy.Request{}, f.reqs[beforeAgyReqs:]...)
			f.mu.Unlock()
			for _, r := range extraReqs {
				if r.Op == agy.OpSend {
					t.Errorf("old Gemini received OpSend: %+v", extraReqs)
				}
			}

			// Close or kill on "lead" by name (no conversation) stops the old Gemini
			// row and leaves the titled Codex replacement untouched.
			if stopKind == action.SessionClose {
				f.mu.Lock()
				f.onClose = nil
				beforeClose := len(f.reqs)
				f.mu.Unlock()
				if _, err := e.Execute(context.Background(), action.Request{
					ID: "close-lead-agy", Kind: action.SessionClose, Target: "lead",
				}); err != nil {
					t.Fatalf("close lead by name failed: %v", err)
				}
				f.mu.Lock()
				gotClose := false
				for _, r := range f.reqs[beforeClose:] {
					if r.Op == agy.OpClose {
						gotClose = true
					}
				}
				f.mu.Unlock()
				if !gotClose {
					t.Errorf("old Gemini did not receive OpClose")
				}
			} else {
				allowKill = true
				if _, err := e.Execute(context.Background(), action.Request{
					ID: "kill-lead-agy", Kind: action.SessionKill, Target: "lead",
				}); err != nil {
					t.Fatalf("kill lead by name failed: %v", err)
				}
				if len(killed) != 2 {
					t.Errorf("killed PIDs = %v, want child 4201 and holder %d", killed, holderPID)
				}
			}
			if !srv.Subscribed(codexID) || len(srv.Calls("thread/unsubscribe")) != 0 {
				t.Errorf("Codex replacement %s was closed instead of old Gemini (unsub=%d)", codexID, len(srv.Calls("thread/unsubscribe")))
			}
		})
	}
}

func listenFakeClaudeHolder(t *testing.T, sid string, pid int) *fakeHolder {
	t.Helper()
	f := &fakeHolder{state: stream.State{Protocol: stream.Protocol, SessionID: sid, PID: pid,
		Queue: []stream.Queued{}, Tasks: []stream.Task{}}}
	ln, err := net.Listen("unix", stream.SocketPath(sid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var r stream.Request
			_ = json.NewDecoder(conn).Decode(&r)
			f.mu.Lock()
			if r.Op != stream.OpState {
				f.got = append(f.got, r)
			}
			st := f.state
			f.mu.Unlock()
			rep := stream.Reply{OK: true}
			if r.Op == stream.OpState {
				rep.State = &st
			}
			_ = json.NewEncoder(conn).Encode(rep)
			_ = conn.Close()
		}
	}()
	return f
}

func convertJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSupersededMarkerScopedToProcessAndCodex(t *testing.T) {
	t.Run("process marker matches P and clears on Q or reused PID", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		proc := t.TempDir()
		t.Setenv("AACP_PROC", proc)

		writeFakeProcStat(t, proc, 5001, "claude", "5555")
		writeFakeProcStat(t, proc, 6002, "claude", "9999")

		if err := markSupersededProcess(streamSID, 5001); err != nil {
			t.Fatalf("markSupersededProcess(P): %v", err)
		}
		if !isSupersededProcess(streamSID, 5001) {
			t.Fatalf("process P should be superseded")
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); err != nil {
			t.Fatalf("marker should remain while live under P: %v", err)
		}

		// Same conversation live under a different process Q: not superseded and marker removed.
		if isSupersededProcess(streamSID, 6002) {
			t.Fatalf("process Q must not inherit superseded marker set for P")
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Fatalf("stale marker was not removed on PID mismatch: %v", err)
		}

		// Same PID reused with a different start time: not superseded and marker removed.
		if err := markSupersededProcess(streamSID, 5001); err != nil {
			t.Fatalf("markSupersededProcess(P) second time: %v", err)
		}
		writeFakeProcStat(t, proc, 5001, "claude", "8888")
		if isSupersededProcess(streamSID, 5001) {
			t.Fatalf("reused PID with new start time must not match P's marker")
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Fatalf("stale marker was not removed on start time mismatch: %v", err)
		}
	})

	t.Run("stale marker neither strips home-session guard nor loses name tie for process Q", func(t *testing.T) {
		home := t.TempDir()
		rt, err := os.MkdirTemp("/tmp", "supex")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt) })
		t.Setenv("HOME", home)
		t.Setenv("XDG_RUNTIME_DIR", rt)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		claudeCfg := filepath.Join(home, ".claude")

		// Process P ran in $HOME and was marked superseded, then exited on its own.
		procFS(t, fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: home, start: "5555",
			args: []string{"claude", "-n", "home", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		if err := markSupersededProcess(streamSID, 5001); err != nil {
			t.Fatal(err)
		}

		// Same conversation resumed outside the panel under process Q in $HOME.
		procFS(t, fakeProc{
			pid: 6002, comm: "claude", ppid: 1, cwd: home, start: "9999",
			args: []string{"claude", "-n", "home", "--resume", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		})
		t.Setenv(sessionsEnv, filepath.Join(claudeCfg, "sessions"))
		sessionFilesIn(t, filepath.Join(claudeCfg, "sessions"), fakeSession{
			pid: 6002, name: "home", start: "9999", sid: streamSID, cwd: home,
		})

		e, _ := newTest(t, "")
		signals := withSignals(t, e, map[int]bool{6002: true}, map[int]int{6002: 1})
		if _, err := e.Execute(context.Background(), action.Request{
			ID: "kill-resumed-home", Kind: action.SessionKill, Target: "home", Conversation: streamSID,
		}); err == nil || !strings.Contains(err.Error(), "runs in the home directory") {
			t.Fatalf("resumed home process Q lost its home-session guard: err=%v signals=%v", err, signals.sent)
		}
		if len(signals.sent) != 0 {
			t.Errorf("signals sent to protected home process Q: %v", signals.sent)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("stale marker was not removed after home-guard check: %v", err)
		}

		// Name tie: mark superseded for P (5001), let Q (6002) run beside a same-name Gemini session.
		writeFakeProcStat(t, procDir(), 5001, "claude", "5555")
		if err := markSupersededProcess(streamSID, 5001); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(procDir(), "5001"))
		_ = addFakeAgyHolder(t, procDir(), t.TempDir(), home, testAgySID, "home", 7766)

		if _, err := e.Execute(context.Background(), action.Request{
			ID: "send-tie", Kind: action.SessionSend, Target: "home", Text: "ambiguous",
		}); !errors.Is(err, action.ErrSessionAmbiguous) {
			t.Fatalf("resumed process Q lost name tie to stale marker: got err=%v, want ErrSessionAmbiguous", err)
		}
		if _, err := os.Stat(stream.SupersededPath(streamSID)); !os.IsNotExist(err) {
			t.Errorf("stale marker was not removed on name-tie mismatch: %v", err)
		}
	})

	t.Run("codex marker clears on observed unload and on close", func(t *testing.T) {
		const threadID = "019c0000-0000-7000-8000-00000000c0de"
		srv, e, p := onCodexContour(t, func(s *codextest.Server) {
			s.Add(codextest.Thread{ID: threadID, CWD: pPathPlaceholder, Status: "idle"})
		})
		srv.Update(threadID, func(th *codextest.Thread) { th.CWD = p.Path })

		waitFor(t, "codex thread loaded", func() bool {
			_, ok := e.codex.Thread(threadID)
			return ok
		})
		th, ok := e.codex.Thread(threadID)
		if !ok {
			t.Fatal("thread disappeared unexpectedly")
		}
		if err := markSupersededCodex(threadID, th.Link.Home()); err != nil {
			t.Fatalf("markSupersededCodex: %v", err)
		}
		if !isSupersededCodex(th) {
			t.Fatalf("loaded codex thread should be superseded")
		}

		// Daemon unloads the thread on its own; next poll clears the superseded marker.
		srv.Unload(threadID)
		waitFor(t, "superseded marker cleared on codex unload", func() bool {
			_, err := os.Stat(stream.SupersededPath(threadID))
			return os.IsNotExist(err)
		})

		// Thread resumes outside the panel: marker is gone, so it is not superseded.
		srv.Set(threadID, "idle")
		waitFor(t, "codex thread reloaded", func() bool {
			_, ok := e.codex.Thread(threadID)
			return ok
		})
		th, _ = e.codex.Thread(threadID)
		if isSupersededCodex(th) {
			t.Fatalf("reloaded codex thread should not be superseded after unload")
		}

		// Closing via Link.Close also clears the superseded marker immediately.
		if err := markSupersededCodex(threadID, th.Link.Home()); err != nil {
			t.Fatalf("markSupersededCodex before close: %v", err)
		}
		if _, err := th.Link.Close(context.Background(), threadID); err != nil {
			t.Fatalf("Link.Close: %v", err)
		}
		if _, err := os.Stat(stream.SupersededPath(threadID)); !os.IsNotExist(err) {
			t.Fatalf("superseded marker was not cleared on Link.Close: %v", err)
		}
	})
}

const pPathPlaceholder = "/tmp"

func TestConvertChildOpeningRecordCheckChildAndReports(t *testing.T) {
	const (
		childClaude1 = "11111111-1111-4111-8111-111111111001"
		childAgy     = "22222222-2222-4222-8222-222222222002"
		childClaude2 = "33333333-3333-4333-8333-333333333003"
		strangerSID  = "44444444-4444-4444-8444-444444444004"
	)

	srv, e, p := onCodexContour(t)
	claudeCfg := p.ConfigDir
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	agyHome := filepath.Join(t.TempDir(), "acme")
	if err := os.MkdirAll(agyHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.AgyHomesEnv, agyHome)

	// Live parent "lead" on Claude stream (streamSID), live stranger, and Claude child "probe".
	parentHolder := onTheStream(t, false)
	t.Setenv(sessionsEnv, "")
	procFS(t,
		fakeProc{
			pid: 5001, comm: "claude", ppid: 1, cwd: p.Path, start: "5555",
			args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "lead", "--session-id", streamSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		},
		fakeProc{
			pid: 5002, comm: "claude", ppid: 1, cwd: p.Path, start: "6666",
			args: []string{"claude", "-n", "probe", "--session-id", childClaude1},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg, "AACP_PARENT=lead"},
		},
		fakeProc{
			pid: 5003, comm: "claude", ppid: 1, cwd: p.Path, start: "7777",
			args: []string{"claude", "-n", "stranger", "--session-id", strangerSID},
			env:  []string{"CLAUDE_CONFIG_DIR=" + claudeCfg},
		},
	)
	proc := procDir()
	sessDir := filepath.Join(claudeCfg, "sessions")
	sessionFilesIn(t, sessDir,
		fakeSession{pid: 5001, name: "lead", start: "5555", sid: streamSID, cwd: p.Path},
		fakeSession{pid: 5002, name: "probe", start: "6666", sid: childClaude1, cwd: p.Path},
		fakeSession{pid: 5003, name: "stranger", start: "7777", sid: strangerSID, cwd: p.Path},
	)
	withSignals(t, e, map[int]bool{5002: true, 7201: true}, map[int]int{5002: 1, 7201: 1})
	prevSend := e.sendSignal
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		err := prevSend(pid, sig)
		if (pid == 5002 || pid == 7201) && err != nil {
			_ = os.RemoveAll(filepath.Join(proc, strconv.Itoa(pid)))
			_ = os.Remove(filepath.Join(sessDir, strconv.Itoa(pid)+".json"))
		}
		return err
	}

	if err := stream.KeepOpened("process-5002-6666", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: streamSID},
		Session:      "probe",
		SessionID:    childClaude1,
		Agent:        schema.AgentClaude,
		Profile:      "acme",
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if got, err := e.CheckChild(ctx, "probe", streamSID); err != nil || got != childClaude1 {
		t.Fatalf("CheckChild before convert = (%q, %v), want %s", got, err, childClaude1)
	}
	if _, err := e.CheckChild(ctx, "probe", strangerSID); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("stranger CheckChild before convert = %v, want refusal", err)
	}

	ownedByLead := func(t *testing.T) []stream.OpenedSession {
		t.Helper()
		rows, err := stream.OpenedSessions()
		if err != nil {
			t.Fatal(err)
		}
		var out []stream.OpenedSession
		for _, r := range rows {
			if r.Conversation == streamSID {
				out = append(out, r)
			}
		}
		return out
	}

	// 1. Convert Claude child "probe" -> Gemini.
	agyLog := fakeLauncher(t, launcher.Report{Session: "probe", Conversation: childAgy, Agent: 7101, Transport: launcher.TransportStream})
	_, newName, _, err := e.Convert(ctx, action.Request{
		ID: "child-conv-1", Kind: action.SessionConvert, Target: "probe", Conversation: childClaude1,
		Project: &action.Project{
			Path: p.Path, Session: "probe", Contour: "acme", Parent: "lead",
			Launch: json.RawMessage(`{"agent":"agy","intent":"Continue from handoff"}`),
		},
	})
	if err != nil || newName != "probe" {
		t.Fatalf("Claude->Gemini child convert = (%q, %v)", newName, err)
	}
	agySpec := readLauncherSpec(t, agyLog)
	if agySpec.Agy == nil || agySpec.Agy.Owner == nil || agySpec.Agy.Owner.Conversation != streamSID {
		t.Fatalf("agy launcher spec did not carry opening owner: %+v", agySpec.Agy)
	}
	// Replace fake Claude child with live fake Gemini holder for childAgy.
	agyHolder := addFakeAgyHolder(t, proc, agyHome, p.Path, childAgy, "probe", 7101)
	agyHolder.mu.Lock()
	agyHolder.state.Summary.Parent = "lead"
	agyHolder.mu.Unlock()
	agyHolder.writeSummary()

	records := ownedByLead(t)
	if len(records) != 1 || records[0].Key != childAgy || records[0].SessionID != childAgy || records[0].Agent != schema.AgentAgy {
		t.Fatalf("after Claude->Gemini, OpenedSessions for lead = %+v, want single record for %s", records, childAgy)
	}
	if got, err := e.CheckChild(ctx, "probe", streamSID); err != nil || got != childAgy {
		t.Fatalf("CheckChild after Claude->Gemini = (%q, %v), want %s", got, err, childAgy)
	}
	if _, err := e.CheckChild(ctx, "probe", strangerSID); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("stranger CheckChild after Claude->Gemini = %v", err)
	}
	if _, err := e.Execute(ctx, action.Request{
		ID: "letter-agy", Kind: action.SessionLetter, Target: "probe", From: streamSID, Text: "follow up on Gemini",
	}); err != nil {
		t.Fatalf("parent letter to converted Gemini child: %v", err)
	}
	if last := agyHolder.lastReq(); last.Op != agy.OpLetter || !strings.Contains(last.Text, "Your parent session lead, which opened you") {
		t.Fatalf("Gemini child letter did not get parent framing: %+v", last)
	}
	if _, err := e.helperReportLetter(ctx, action.Request{
		ID: "rep-agy", Kind: action.SessionLetter, Target: "lead", Conversation: streamSID,
		Report: &action.HelperReport{Thread: childAgy, Parent: streamSID}, Text: "Gemini child report",
	}); err != nil {
		t.Fatalf("helperReportLetter for converted Gemini child: %v", err)
	}
	if asked := parentHolder.asked(); len(asked) != 1 || !strings.Contains(asked[0].Text, "Gemini child report") {
		t.Fatalf("parent did not receive converted Gemini child report: %+v", asked)
	}

	// 2. Convert Gemini child "probe" -> Codex.
	_, codexName, _, err := e.Convert(ctx, action.Request{
		ID: "child-conv-2", Kind: action.SessionConvert, Target: "probe", Conversation: childAgy,
		Project: &action.Project{
			Path: p.Path, Session: "probe", ConfigDir: claudeCfg, Parent: "lead",
			Launch: json.RawMessage(`{"agent":"codex","intent":"Continue from Gemini handoff"}`),
		},
	})
	if err != nil || !strings.HasPrefix(codexName, "codex-") {
		t.Fatalf("Gemini->Codex child convert = (%q, %v)", codexName, err)
	}
	th := e.codex.Find("probe")
	if len(th) != 1 {
		t.Fatalf("converted Codex child not found by title probe: %+v", th)
	}
	codexID := th[0].ID

	records = ownedByLead(t)
	if len(records) != 1 || records[0].Key != codexID || records[0].SessionID != codexID || records[0].Agent != schema.AgentCodex {
		t.Fatalf("after Gemini->Codex, OpenedSessions for lead = %+v, want single record for %s", records, codexID)
	}
	if got, err := e.CheckChild(ctx, "probe", streamSID); err != nil || got != codexID {
		t.Fatalf("CheckChild(probe) after Gemini->Codex = (%q, %v), want %s", got, err, codexID)
	}
	if _, err := e.CheckChild(ctx, "probe", strangerSID); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("stranger CheckChild after Gemini->Codex = %v", err)
	}
	// Complete the initial handoff turn on Codex and verify its live report reaches the parent.
	srv.Item(codexID, "turn-1", map[string]any{"type": "agentMessage", "id": "m1", "text": "live codex turn report"})
	srv.Complete(codexID, "completed", "")
	waitFor(t, "live codex report delivered to parent", func() bool { return len(parentHolder.asked()) >= 2 })
	if asked := parentHolder.asked(); !strings.Contains(asked[1].Text, "live codex turn report") {
		t.Fatalf("live codex report missing text: %+v", asked[1])
	}
	waitFor(t, "codex thread idle after handoff turn", func() bool {
		raw, err := os.ReadFile(stream.StatePath(codexID))
		if err != nil {
			return false
		}
		var st stream.Summary
		return json.Unmarshal(raw, &st) == nil && !st.Busy
	})
	if _, err := e.Execute(ctx, action.Request{
		ID: "letter-cx", Kind: action.SessionLetter, Target: "probe", From: streamSID, Text: "follow up on Codex",
	}); err != nil {
		t.Fatalf("parent letter to converted Codex child: %v", err)
	}
	turns := srv.Calls("turn/start")
	if len(turns) < 2 || !strings.Contains(string(turns[len(turns)-1]), "Your parent session lead, which opened you") {
		t.Fatalf("Codex child letter did not get parent framing: %s", turns)
	}
	if _, err := e.helperReportLetter(ctx, action.Request{
		ID: "rep-cx", Kind: action.SessionLetter, Target: "lead", Conversation: streamSID,
		Report: &action.HelperReport{Thread: codexID, Parent: streamSID}, Text: "Codex child report",
	}); err != nil {
		t.Fatalf("helperReportLetter for converted Codex child: %v", err)
	}
	if asked := parentHolder.asked(); len(asked) != 3 || !strings.Contains(asked[2].Text, "Codex child report") {
		t.Fatalf("parent did not receive converted Codex child report: %+v", asked)
	}

	// 3. Convert Codex child "probe" -> Claude.
	fakeLauncher(t, launcher.Report{Session: "probe", Conversation: childClaude2, Agent: 7201, Transport: launcher.TransportStream})
	writeFakeProcStat(t, proc, 7201, "claude", "99999")
	if err := os.WriteFile(filepath.Join(proc, "7201", "cmdline"),
		[]byte(strings.Join([]string{"claude", "-n", "probe", "--session-id", childClaude2}, "\x00")+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "7201", "environ"), []byte("CLAUDE_CONFIG_DIR="+claudeCfg+"\x00AACP_PARENT=lead\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.Path, filepath.Join(proc, "7201", "cwd")); err != nil {
		t.Fatal(err)
	}
	sessionFilesIn(t, sessDir,
		fakeSession{pid: 5001, name: "lead", start: "5555", sid: streamSID, cwd: p.Path},
		fakeSession{pid: 5003, name: "stranger", start: "7777", sid: strangerSID, cwd: p.Path},
		fakeSession{pid: 7201, name: "probe", start: "99999", sid: childClaude2, cwd: p.Path},
	)
	_, claudeName, _, err := e.Convert(ctx, action.Request{
		ID: "child-conv-3", Kind: action.SessionConvert, Target: codexName, Conversation: codexID,
		Project: &action.Project{
			Path: p.Path, Session: "probe", ConfigDir: claudeCfg, Parent: "lead",
			Launch: json.RawMessage(`{"agent":"claude","intent":"Continue from Codex handoff"}`),
		},
	})
	if err != nil || claudeName != "probe" {
		t.Fatalf("Codex->Claude child convert = (%q, %v)", claudeName, err)
	}

	records = ownedByLead(t)
	if len(records) != 1 || records[0].Key != "process-7201-99999" || records[0].SessionID != childClaude2 || records[0].Agent != schema.AgentClaude {
		t.Fatalf("after Codex->Claude, OpenedSessions for lead = %+v, want single record for process-7201-99999", records)
	}
	if got, err := e.CheckChild(ctx, "probe", streamSID); err != nil || got != childClaude2 {
		t.Fatalf("CheckChild(probe) after Codex->Claude = (%q, %v), want %s", got, err, childClaude2)
	}
	if _, err := e.CheckChild(ctx, "probe", strangerSID); err == nil || !strings.Contains(err.Error(), "not opened") {
		t.Fatalf("stranger CheckChild after Codex->Claude = %v", err)
	}
	// Parent can close the final replacement by the same name.
	if _, err := e.Execute(ctx, action.Request{ID: "close-final", Kind: action.SessionClose, Target: "probe", Caller: streamSID}); err != nil {
		t.Fatalf("parent close of converted Claude child: %v", err)
	}
}
