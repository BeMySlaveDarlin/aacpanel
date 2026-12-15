package session

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/contours"
	"aacpanel/internal/mcp"
	"aacpanel/internal/stream"
)

type childSummaryRow struct {
	ID     string `json:"id"`
	Depth  int    `json:"depth"`
	Parent string `json:"parent"`
	Agent  string `json:"agent"`
}

const seedChildSummariesPy = `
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

func writeChildAgySummaries(t *testing.T, home string, rows []childSummaryRow) {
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
	out, err := exec.Command(py, "-I", "-c", seedChildSummariesPy, dbPath, string(raw)).CombinedOutput()
	if err != nil {
		t.Fatalf("seed child summaries db: %v\n%s", err, out)
	}
}

func TestOpenResumesClosedChildLatestRootSkippingSubagents(t *testing.T) {
	const (
		oldRootID   = "00000001-1111-4111-8111-111111111111"
		subID       = "00000002-2222-4222-8222-222222222222"
		newRootID   = "00000003-3333-4333-8333-333333333333"
		strangerID  = "00000004-4444-4444-8444-444444444444"
		newParentID = "00000005-5555-4555-8555-555555555555"
	)

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	agyHome := filepath.Join(homeDir, ".gemini")
	t.Setenv(contours.AgentsEnv, "claude,codex,agy")
	t.Setenv(contours.AgyHomesEnv, agyHome)

	writeChildAgySummaries(t, agyHome, []childSummaryRow{
		{ID: oldRootID, Depth: 0},
		{ID: newRootID, Depth: 0},
		{ID: subID, Depth: 1, Parent: newRootID, Agent: "investigator"},
	})

	// Seed records in ascending lexicographic order so taking the first match
	// picks oldRootID, and sorting without depth filtering picks subID.
	if err := stream.KeepOpened(oldRootID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "worker-app", SessionID: oldRootID, Agent: "agy", Profile: "personal",
		OpenedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(subID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "worker-app", SessionID: subID, Agent: "agy", Profile: "personal",
		OpenedAt: 4000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(newRootID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "worker-app", SessionID: newRootID, Agent: "agy", Profile: "personal",
		OpenedAt: 3000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(strangerID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "other-lead", Conversation: other},
		Session:      "worker-app", SessionID: strangerID, Agent: "agy", Profile: "personal",
		OpenedAt: 5000,
	}); err != nil {
		t.Fatal(err)
	}

	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"session worker-app resumed","contour":"personal"}`)
	h := hostWith(t, "", url)

	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{"resume": "worker-app"})
	if failed || !strings.Contains(said, "resumed child worker-app (conversation "+newRootID+")") {
		t.Fatalf("closed child resume = %q (failed=%v), want %s", said, failed, newRootID)
	}
	calls := p.calls()
	if len(calls) != 1 {
		t.Fatalf("panel calls = %d, want 1: %v", len(calls), calls)
	}
	params := calls[0]["params"].(map[string]any)
	if calls[0]["kind"] != "session.resume" || calls[0]["target"] != "worker-app" ||
		params["session"] != newRootID || params["name"] != "worker-app" ||
		params["agent"] != "agy" || params["contour"] != "personal" {
		t.Fatalf("panel request = %v", calls[0])
	}

	// PassOwners preserves OpenedAt so parent fresh restart keeps the same ordering.
	if _, err := stream.PassOwners(mine, stream.SessionOwner{Name: "lead", Conversation: newParentID}); err != nil {
		t.Fatal(err)
	}
	said, failed = call(t, Open(h), boundAs("lead", newParentID), map[string]any{"resume": "worker-app"})
	if failed || !strings.Contains(said, newRootID) {
		t.Fatalf("after PassOwners closed child resume = %q (failed=%v), want %s", said, failed, newRootID)
	}
}

func TestOpenClosedChildSubagentOnlyClaudeAndCodexCases(t *testing.T) {
	const (
		rootID       = "10000001-1111-4111-8111-111111111111"
		subOnlyID    = "10000002-2222-4222-8222-222222222222"
		claudeOldID  = "20000001-1111-4111-8111-111111111111"
		claudeNewID  = "20000002-2222-4222-8222-222222222222"
		codexChildID = "30000001-1111-4111-8111-111111111111"
	)

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	agyHome := filepath.Join(homeDir, ".gemini")
	t.Setenv(contours.AgentsEnv, "claude,codex,agy")
	t.Setenv(contours.AgyHomesEnv, agyHome)

	writeChildAgySummaries(t, agyHome, []childSummaryRow{
		{ID: rootID, Depth: 0},
		{ID: subOnlyID, Depth: 1, Parent: rootID, Agent: "research"},
	})

	if err := stream.KeepOpened(subOnlyID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "sub-only", SessionID: subOnlyID, Agent: "agy", Profile: "personal",
		OpenedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened("process-11-100", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "cl-child", SessionID: claudeOldID, Agent: "claude", Profile: "work",
		OpenedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened("process-12-200", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "cl-child", SessionID: claudeNewID, Agent: "claude", Profile: "work",
		OpenedAt: 2000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := stream.KeepOpened(codexChildID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: mine},
		Session:      "cx-child", SessionID: codexChildID, Agent: "codex", Profile: "work",
		OpenedAt: 2000,
	}); err != nil {
		t.Fatal(err)
	}

	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"session cl-child resumed","contour":"work"}`)
	h := hostWith(t, "", url)

	// Subagent-only child refuses and names the depth-0 root without calling the panel.
	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{"resume": "sub-only"})
	if !failed || !strings.Contains(said, rootID) || !strings.Contains(said, "research") {
		t.Fatalf("sub-only child = %q (failed=%v), want refusal naming root %s", said, failed, rootID)
	}
	if len(p.calls()) != 0 {
		t.Fatalf("sub-only refusal called panel: %v", p.calls())
	}

	// Codex child refuses cleanly without calling the panel.
	said, failed = call(t, Open(h), boundAs("lead", mine), map[string]any{"resume": "cx-child"})
	if !failed || !strings.Contains(said, "Codex") {
		t.Fatalf("codex child = %q (failed=%v), want Codex refusal", said, failed)
	}
	if len(p.calls()) != 0 {
		t.Fatalf("codex refusal called panel: %v", p.calls())
	}

	// Claude child resolves to its newest UUID without setting agent=agy.
	said, failed = call(t, Open(h), boundAs("lead", mine), map[string]any{"resume": "cl-child"})
	if failed || !strings.Contains(said, claudeNewID) {
		t.Fatalf("claude child = %q (failed=%v), want %s", said, failed, claudeNewID)
	}
	calls := p.calls()
	if len(calls) != 1 {
		t.Fatalf("panel calls = %d, want 1", len(calls))
	}
	params := calls[0]["params"].(map[string]any)
	if params["session"] != claudeNewID || params["name"] != "cl-child" || params["agent"] != nil {
		t.Fatalf("claude child params = %v", params)
	}
}

// Sanity check that an empty Binding refuses unknown names with a uuid-mentioning error.
func TestOpenClosedChildUnknownNameMentionsUUID(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_, url := startPanel(t, http.StatusOK, `{"ok":true}`)
	h := hostWith(t, "", url)
	said, failed := call(t, Open(h), mcp.Bind(func() (mcp.Binding, error) {
		return mcp.Binding{Place: mcp.Place{ConfigDir: "/home/u/.claude", Dir: "/srv/proj"}, SessionID: mine}, nil
	}), map[string]any{"resume": "no-such-child"})
	if !failed || !strings.Contains(said, "uuid") {
		t.Fatalf("unknown child = %q (failed=%v), want uuid hint", said, failed)
	}
}
