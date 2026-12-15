package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type summaryRow struct {
	ID     string `json:"id"`
	Depth  int    `json:"depth"`
	Parent string `json:"parent"`
	Agent  string `json:"agent"`
}

const seedSummariesScript = `
import json, os, sqlite3, sys

db_path, wal_flag, rows_json = sys.argv[1], sys.argv[2] == "1", sys.argv[3]
os.makedirs(os.path.dirname(db_path), exist_ok=True)
db = sqlite3.connect(db_path)
if wal_flag:
    db.execute("PRAGMA journal_mode=wal")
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

func writeSummariesDB(t *testing.T, home string, wal bool, rows []summaryRow) string {
	t.Helper()
	py, err := pythonBin()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(home, "antigravity-cli", "conversation_summaries.db")
	walArg := "0"
	if wal {
		walArg = "1"
	}
	out, err := exec.Command(py, "-I", "-c", seedSummariesScript, dbPath, walArg, string(raw)).CombinedOutput()
	if err != nil {
		t.Fatalf("seed summaries db: %v\n%s", err, out)
	}
	return dbPath
}

func TestLineageCheckRoot(t *testing.T) {
	ctx := context.Background()
	const (
		rootID = "13bdc125-f27d-46fc-b6ff-6ffae168a2ba"
		midID  = "22222222-f27d-46fc-b6ff-6ffae168a2ba"
		sub1ID = "1ca27943-b6c4-4814-8e3d-592ae019f890"
		sub2ID = "33333333-b6c4-4814-8e3d-592ae019f890"
		orphID = "44444444-b6c4-4814-8e3d-592ae019f890"
		missRt = "55555555-b6c4-4814-8e3d-592ae019f890"
		cycA   = "66666666-b6c4-4814-8e3d-592ae019f890"
		cycB   = "77777777-b6c4-4814-8e3d-592ae019f890"
	)

	// Missing DB passes cleanly without spawning python3.
	emptyHome := t.TempDir()
	if err := CheckRoot(ctx, emptyHome, sub1ID); err != nil {
		t.Fatalf("missing summaries db failed CheckRoot: %v", err)
	}

	home := t.TempDir()
	writeSummariesDB(t, home, false, []summaryRow{
		{ID: rootID, Depth: 0},
		{ID: midID, Depth: 1, Parent: rootID, Agent: "coordinator"},
		{ID: sub1ID, Depth: 1, Parent: rootID, Agent: "investigator"},
		{ID: sub2ID, Depth: 2, Parent: midID, Agent: "research"},
		{ID: orphID, Depth: 1, Parent: missRt, Agent: "worker"},
		{ID: cycA, Depth: 1, Parent: cycB, Agent: "looper"},
		{ID: cycB, Depth: 1, Parent: cycA, Agent: "looper"},
	})

	// Root conversation passes.
	if err := CheckRoot(ctx, home, rootID); err != nil {
		t.Fatalf("root conversation rejected: %v", err)
	}

	// Unknown conversation passes.
	if err := CheckRoot(ctx, home, "99999999-b6c4-4814-8e3d-592ae019f890"); err != nil {
		t.Fatalf("unknown conversation rejected: %v", err)
	}

	// Depth-1 subagent refuses and names agent + root.
	err := CheckRoot(ctx, home, sub1ID)
	var se *SubagentError
	if !errors.As(err, &se) || se.AgentName != "investigator" || se.Root != rootID {
		t.Fatalf("depth-1 CheckRoot = %v (%+v), want SubagentError with agent=investigator root=%s", err, se, rootID)
	}
	if !strings.Contains(err.Error(), "investigator") || !strings.Contains(err.Error(), rootID) {
		t.Fatalf("depth-1 error %q missing agent or root", err.Error())
	}

	// Depth-2 subagent walks parent chain to depth-0 root (not depth-1 midID).
	err = CheckRoot(ctx, home, sub2ID)
	if !errors.As(err, &se) || se.AgentName != "research" || se.Root != rootID {
		t.Fatalf("depth-2 CheckRoot = %v (%+v), want root=%s (not %s)", err, se, rootID, midID)
	}
	if strings.Contains(err.Error(), midID) || !strings.Contains(err.Error(), rootID) {
		t.Fatalf("depth-2 error %q should name root %s, not intermediate %s", err.Error(), rootID, midID)
	}

	// Missing parent row still refuses and names recorded parent.
	err = CheckRoot(ctx, home, orphID)
	if !errors.As(err, &se) || se.Root != missRt || !strings.Contains(err.Error(), missRt) {
		t.Fatalf("orphan parent CheckRoot = %v (%+v), want root=%s", err, se, missRt)
	}

	// Cyclic parent chain terminates cleanly, refuses, and reports empty Root.
	err = CheckRoot(ctx, home, cycA)
	if !errors.As(err, &se) || se.Root != "" {
		t.Fatalf("cyclic CheckRoot = %v (%+v), want SubagentError with empty Root", err, se)
	}
}

func TestLineageReadsWALInReadOnlyDirWithoutShm(t *testing.T) {
	ctx := context.Background()
	const (
		rootID = "aaaaaaaa-1111-4111-8111-111111111111"
		subID  = "bbbbbbbb-2222-4222-8222-222222222222"
	)
	home := t.TempDir()
	dbPath := writeSummariesDB(t, home, true, []summaryRow{
		{ID: rootID, Depth: 0},
		{ID: subID, Depth: 1, Parent: rootID, Agent: "self"},
	})
	dir := filepath.Dir(dbPath)
	for _, suf := range []string{"-shm", "-wal"} {
		_ = os.Remove(dbPath + suf)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	err := CheckRoot(ctx, home, subID)
	var se *SubagentError
	if !errors.As(err, &se) || se.Root != rootID || se.AgentName != "self" {
		t.Fatalf("WAL read-only dir CheckRoot = %v (%+v), want root=%s", err, se, rootID)
	}
}

func TestLookupLineageInHomes(t *testing.T) {
	ctx := context.Background()
	const (
		rootID = "cccccccc-1111-4111-8111-111111111111"
		subID  = "dddddddd-2222-4222-8222-222222222222"
	)
	home1 := t.TempDir()
	home2 := t.TempDir()
	writeSummariesDB(t, home2, false, []summaryRow{
		{ID: rootID, Depth: 0},
		{ID: subID, Depth: 1, Parent: rootID, Agent: "investigator"},
	})
	lin, err := LookupLineageInHomes(ctx, []string{home1, home2, home2}, subID)
	if err != nil {
		t.Fatalf("LookupLineageInHomes: %v", err)
	}
	if !lin.IsSubagent() || lin.Root != rootID || lin.AgentName != "investigator" {
		t.Fatalf("LookupLineageInHomes = %+v, want subagent of %s", lin, rootID)
	}
}
