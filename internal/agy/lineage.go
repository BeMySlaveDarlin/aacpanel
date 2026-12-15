package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const lineageQueryTimeout = 5 * time.Second

// Lineage describes a conversation's position in agy's conversation hierarchy
// as recorded in <home>/antigravity-cli/conversation_summaries.db.
type Lineage struct {
	Found     bool   `json:"found"`
	Depth     int    `json:"depth"`
	AgentName string `json:"agentName"`
	Parent    string `json:"parent"`
	Root      string `json:"root"`
}

// IsSubagent reports whether the conversation is a non-root subagent conversation.
func (l Lineage) IsSubagent() bool {
	return l.Found && (l.Depth > 0 || l.Parent != "")
}

// SubagentError reports a refused resume/restart on a subagent conversation and
// names the root conversation to resume instead when known.
type SubagentError struct {
	Conversation string
	AgentName    string
	Root         string
}

func (e *SubagentError) Error() string {
	who := "an agy subagent"
	if e.AgentName != "" {
		who = fmt.Sprintf("an agy subagent (%s)", e.AgentName)
	}
	if e.Root != "" {
		return fmt.Sprintf("conversation %s is %s, root is %s; resume %s instead", e.Conversation, who, e.Root, e.Root)
	}
	return fmt.Sprintf("conversation %s is %s with no recorded root conversation and cannot be resumed", e.Conversation, who)
}

const lineageScript = `
import json, sqlite3, sys, urllib.parse

path, cid = sys.argv[1], sys.argv[2]
quoted = urllib.parse.quote(path, safe="/")

def open_ro():
    db = sqlite3.connect(f"file:{quoted}?mode=ro", uri=True, timeout=2.0)
    try:
        db.execute("SELECT 1 FROM conversation_summaries LIMIT 1")
        return db
    except sqlite3.OperationalError as err:
        db.close()
        if "no such table" in str(err).lower():
            return None
    db = sqlite3.connect(f"file:{quoted}?mode=ro&immutable=1", uri=True, timeout=2.0)
    try:
        db.execute("SELECT 1 FROM conversation_summaries LIMIT 1")
        return db
    except sqlite3.OperationalError as err:
        db.close()
        if "no such table" in str(err).lower():
            return None
        raise

db = open_ro()
if db is None:
    print('{"found":false}')
    sys.exit(0)

try:
    row = db.execute(
        "SELECT nesting_depth, parent_conversation_id, agent_name "
        "FROM conversation_summaries WHERE conversation_id = ?",
        (cid,),
    ).fetchone()
    if row is None:
        print('{"found":false}')
        sys.exit(0)
    depth = int(row[0] or 0)
    parent = (row[1] or "").strip()
    agent_name = (row[2] or "").strip()
    root = ""
    if depth > 0 or parent:
        cur = parent
        seen = {cid}
        for _ in range(64):
            if not cur or cur in seen:
                root = ""
                break
            seen.add(cur)
            prow = db.execute(
                "SELECT nesting_depth, parent_conversation_id "
                "FROM conversation_summaries WHERE conversation_id = ?",
                (cur,),
            ).fetchone()
            if prow is None:
                root = cur
                break
            pdepth = int(prow[0] or 0)
            pparent = (prow[1] or "").strip()
            if pdepth == 0 and not pparent:
                root = cur
                break
            if not pparent or pparent in seen:
                root = ""
                break
            cur = pparent
    print(json.dumps({
        "found": True,
        "depth": depth,
        "agentName": agent_name,
        "parent": parent,
        "root": root,
    }))
finally:
    db.close()
`

func pythonBin() (string, error) {
	if p, err := exec.LookPath("python3"); err == nil {
		return p, nil
	}
	const fallback = "/usr/bin/python3"
	info, err := os.Stat(fallback)
	if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
		return fallback, nil
	}
	return "", errors.New("python3 is not available to read agy conversation_summaries.db")
}

// LookupLineage reads <home>/antigravity-cli/conversation_summaries.db and
// returns the conversation's depth and root ancestor. Missing summary
// databases or missing rows return Lineage{Found: false}, nil.
func LookupLineage(ctx context.Context, home, conversationID string) (Lineage, error) {
	if home == "" || conversationID == "" {
		return Lineage{}, nil
	}
	dbPath := filepath.Join(home, "antigravity-cli", "conversation_summaries.db")
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return Lineage{}, nil
		}
		return Lineage{}, err
	}
	py, err := pythonBin()
	if err != nil {
		return Lineage{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, lineageQueryTimeout)
	defer cancel()

	cmd := exec.CommandContext(qctx, py, "-I", "-c", lineageScript, dbPath, conversationID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return Lineage{}, fmt.Errorf("read %s: %s (%w)", dbPath, msg, err)
		}
		return Lineage{}, fmt.Errorf("read %s: %w", dbPath, err)
	}
	var lin Lineage
	if err := json.Unmarshal(stdout.Bytes(), &lin); err != nil {
		return Lineage{}, fmt.Errorf("decode lineage from %s: %w", dbPath, err)
	}
	return lin, nil
}

// LookupLineageInHomes searches each unique agy home for conversationID and
// returns the first match. If no home has the conversation and at least one
// lookup failed, that error is returned.
func LookupLineageInHomes(ctx context.Context, homes []string, conversationID string) (Lineage, error) {
	if conversationID == "" {
		return Lineage{}, nil
	}
	seen := make(map[string]bool, len(homes))
	var firstErr error
	for _, h := range homes {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		clean := filepath.Clean(h)
		key := clean
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			key = real
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		lin, err := LookupLineage(ctx, clean, conversationID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if lin.Found {
			return lin, nil
		}
	}
	if firstErr != nil {
		return Lineage{}, firstErr
	}
	return Lineage{}, nil
}

// CheckRoot verifies that conversationID is not a subagent conversation in
// home's conversation_summaries.db. Missing databases or unknown rows pass so
// freshly created or unindexed conversations are not blocked.
func CheckRoot(ctx context.Context, home, conversationID string) error {
	lin, err := LookupLineage(ctx, home, conversationID)
	if err != nil {
		return fmt.Errorf("cannot verify whether agy conversation %s is a root conversation: %w", conversationID, err)
	}
	if lin.IsSubagent() {
		return &SubagentError{
			Conversation: conversationID,
			AgentName:    lin.AgentName,
			Root:         lin.Root,
		}
	}
	return nil
}
