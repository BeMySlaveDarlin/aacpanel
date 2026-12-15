package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
)

type testSummaryRow struct {
	ID     string `json:"id"`
	Depth  int    `json:"depth"`
	Parent string `json:"parent"`
	Agent  string `json:"agent"`
}

const testSeedSummariesPy = `
import json, os, sqlite3, sys
db_path, rows_json = sys.argv[1], sys.argv[2]
os.makedirs(os.path.dirname(db_path), exist_ok=True)
db = sqlite3.connect(db_path)
db.execute("""
    CREATE TABLE conversation_summaries (
        conversation_id text PRIMARY KEY,
        agent_name text NOT NULL DEFAULT "",
        parent_conversation_id text NOT NULL DEFAULT "",
        nesting_depth integer NOT NULL DEFAULT 0
    )
""")
for r in json.loads(rows_json):
    db.execute(
        "INSERT INTO conversation_summaries (conversation_id, agent_name, parent_conversation_id, nesting_depth) VALUES (?, ?, ?, ?)",
        (r["id"], r.get("agent", ""), r.get("parent", ""), r.get("depth", 0)),
    )
db.commit()
db.close()
`

func writeTestAgySummaries(t *testing.T, home string, rows []testSummaryRow) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		py = "/usr/bin/python3"
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(home, "antigravity-cli", "conversation_summaries.db")
	out, err := exec.Command(py, "-I", "-c", testSeedSummariesPy, dbPath, string(raw)).CombinedOutput()
	if err != nil {
		t.Fatalf("seed summaries db: %v\n%s", err, out)
	}
}

func TestAgyResumeRefusesSubagentAndAllowsRoot(t *testing.T) {
	const (
		rootID = "13bdc125-f27d-46fc-b6ff-6ffae168a2ba"
		midID  = "22222222-f27d-46fc-b6ff-6ffae168a2ba"
		sub1ID = "1ca27943-b6c4-4814-8e3d-592ae019f890"
		sub2ID = "33333333-b6c4-4814-8e3d-592ae019f890"
	)

	rt, err := os.MkdirTemp("/tmp", "agyroot")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	t.Setenv(seenDirEnv, t.TempDir())

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	agyHome := filepath.Join(homeDir, ".gemini")
	if err := os.MkdirAll(agyHome, 0o755); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cwd := filepath.Join(root, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(hostcfg.ProjectRootsEnv, root)
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	t.Setenv(registry.AgyHomesEnv, agyHome)

	writeTestAgySummaries(t, agyHome, []testSummaryRow{
		{ID: rootID, Depth: 0},
		{ID: midID, Depth: 1, Parent: rootID, Agent: "coordinator"},
		{ID: sub1ID, Depth: 1, Parent: rootID, Agent: "investigator"},
		{ID: sub2ID, Depth: 2, Parent: midID, Agent: "research"},
	})

	specFile := filepath.Join(t.TempDir(), "resumed-spec.json")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := `#!/bin/sh
cat > ` + specFile + `
printf '{"session":"gem-root","dir":"` + cwd + `","agent":4301,"transport":"stream","conversation":"` + rootID + `"}\n'
`
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)

	fakeAgyBin := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(fakeAgyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", fakeAgyBin)

	e := New(nil, "")
	ctx := context.Background()

	// Depth-1 subagent is refused with root conversation id and never spawns a holder.
	_, err = e.Execute(ctx, action.Request{
		ID:      "res-sub1",
		Kind:    action.SessionResume,
		Agent:   action.ResumeAgy,
		Target:  "gem-sub",
		Resume:  sub1ID,
		Project: &action.Project{Path: cwd, Session: "gem-sub", Contour: "personal"},
	})
	var se *agy.SubagentError
	if !errors.As(err, &se) || se.Root != rootID || se.AgentName != "investigator" {
		t.Fatalf("sub1 resume = %v, want SubagentError naming investigator and root %s", err, rootID)
	}
	if _, statErr := os.Stat(specFile); !os.IsNotExist(statErr) {
		t.Fatalf("subagent resume launched holder unexpectedly: %v", statErr)
	}

	// Depth-2 subagent walks to depth-0 root rather than depth-1 parent.
	_, err = e.Execute(ctx, action.Request{
		ID:      "res-sub2",
		Kind:    action.SessionResume,
		Agent:   action.ResumeAgy,
		Target:  "gem-sub2",
		Resume:  sub2ID,
		Project: &action.Project{Path: cwd, Session: "gem-sub2", Contour: "personal"},
	})
	if !errors.As(err, &se) || se.Root != rootID || strings.Contains(err.Error(), midID) {
		t.Fatalf("sub2 resume = %v, want root %s (not %s)", err, rootID, midID)
	}
	if _, statErr := os.Stat(specFile); !os.IsNotExist(statErr) {
		t.Fatalf("depth-2 subagent resume launched holder unexpectedly: %v", statErr)
	}

	// Root conversation passes and launches holder.
	detail, err := e.Execute(ctx, action.Request{
		ID:      "res-root",
		Kind:    action.SessionResume,
		Agent:   action.ResumeAgy,
		Target:  "gem-root",
		Resume:  rootID,
		Project: &action.Project{Path: cwd, Session: "gem-root", Contour: "personal"},
	})
	if err != nil || !strings.Contains(detail, rootID) {
		t.Fatalf("root resume = %q, %v", detail, err)
	}
	raw, readErr := os.ReadFile(specFile)
	if readErr != nil {
		t.Fatalf("root resume did not invoke launcher: %v", readErr)
	}
	var got launcher.Spec
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode launched spec: %v", err)
	}
	if got.Resume != rootID {
		t.Fatalf("launched spec Resume = %q, want %q", got.Resume, rootID)
	}
}

func TestAgyRestartAndSwitchRefuseSubagentBeforeClosingHolder(t *testing.T) {
	const (
		rootID = "aaaaaaaa-1111-4111-8111-111111111111"
		subID  = "bbbbbbbb-2222-4222-8222-222222222222"
	)
	f := startFakeAgyHolder(t, subID, "gem-sub")
	t.Setenv(hostcfg.ProjectRootsEnv, f.cwd)
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	writeTestAgySummaries(t, f.home, []testSummaryRow{
		{ID: rootID, Depth: 0},
		{ID: subID, Depth: 1, Parent: rootID, Agent: "investigator"},
	})

	e := New(nil, "")
	ctx := context.Background()

	// session.restart with resume refuses subagent without closing the live holder.
	_, _, err := e.Restart(ctx, action.Request{
		ID: "rs-sub", Kind: action.SessionRestart, Target: "gem-sub",
		Agent: action.ResumeAgy, Conversation: subID, Resume: subID,
	})
	var se *agy.SubagentError
	if !errors.As(err, &se) || se.Root != rootID {
		t.Fatalf("restart-with-resume on subagent = %v, want SubagentError root=%s", err, rootID)
	}

	// MCP reconnect (resume) refuses subagent before closing holder.
	_, err = e.Execute(ctx, action.Request{
		ID: "mcp-sub", Kind: action.SessionMcp, Target: "gem-sub",
		Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect},
	})
	if !errors.As(err, &se) || se.Root != rootID {
		t.Fatalf("mcp reconnect on subagent = %v, want SubagentError root=%s", err, rootID)
	}

	// Switch to tmux refuses subagent before closing holder.
	_, err = e.Execute(ctx, action.Request{
		ID: "sw-sub", Kind: action.SessionSwitch, Target: "gem-sub",
		Switch: &action.Switch{To: action.SwitchConsole},
	})
	if !errors.As(err, &se) || se.Root != rootID {
		t.Fatalf("switch stream->tmux on subagent = %v, want SubagentError root=%s", err, rootID)
	}

	f.mu.Lock()
	reqs := append([]agy.Request{}, f.reqs...)
	f.mu.Unlock()
	for _, r := range reqs {
		if r.Op == agy.OpClose {
			t.Fatalf("live holder received OpClose despite subagent refusal: %+v", reqs)
		}
	}
}

func TestAgyTmuxRestartAndSwitchRefuseSubagentBeforeClosing(t *testing.T) {
	const (
		rootID = "cccccccc-1111-4111-8111-111111111111"
		subID  = "dddddddd-2222-4222-8222-222222222222"
	)
	stand := setupAgyTmuxStand(t, "gem-tmux-sub", subID, goldenAgyIdleDefault)
	writeTestAgySummaries(t, stand.home, []testSummaryRow{
		{ID: rootID, Depth: 0},
		{ID: subID, Depth: 1, Parent: rootID, Agent: "research"},
	})

	e := New(nil, "")
	e.poll, e.soft = 10*time.Millisecond, 200*time.Millisecond
	ctx := context.Background()

	_, _, err := e.Restart(ctx, action.Request{
		ID: "tm-rs", Kind: action.SessionRestart, Target: "gem-tmux-sub",
		Conversation: subID, Resume: subID,
	})
	var se *agy.SubagentError
	if !errors.As(err, &se) || se.Root != rootID {
		t.Fatalf("tmux restart-with-resume on subagent = %v, want SubagentError root=%s", err, rootID)
	}

	_, err = e.Execute(ctx, action.Request{
		ID: "tm-sw", Kind: action.SessionSwitch, Target: "gem-tmux-sub",
		Switch: &action.Switch{To: action.SwitchStream},
	})
	if !errors.As(err, &se) || se.Root != rootID {
		t.Fatalf("tmux switch on subagent = %v, want SubagentError root=%s", err, rootID)
	}

	if raw, err := os.ReadFile(stand.keyLog); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	} else if strings.Contains(string(raw), "TMUX:kill-session") {
		t.Fatalf("tmux session was killed despite subagent refusal:\n%s", raw)
	}
}
