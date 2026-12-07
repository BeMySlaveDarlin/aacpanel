package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Ask puts one request to the holder of a conversation.
func Ask(ctx context.Context, sessionID string, req Request) (Reply, error) {
	if !uuidLike(sessionID) {
		return Reply{}, fmt.Errorf("the session id %q is not a uuid", sessionID)
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", SocketPath(sessionID))
	if err != nil {
		return Reply{}, fmt.Errorf("the session is not held on the stream: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(requestWait(req) + 15*time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Reply{}, err
	}
	var reply Reply
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		return Reply{}, fmt.Errorf("the holder did not answer: %w", err)
	}
	return reply, nil
}

// Held reads the state file of a conversation and says whether a live holder
// keeps it with claude at pid. A `claude -p` with no such file is someone
// else's run — an SDK reviewer, a one-shot question — and not a session of the
// panel, whatever its flags.
func Held(sessionID string, pid int) (Summary, bool) {
	if !uuidLike(sessionID) {
		return Summary{}, false
	}
	raw, err := os.ReadFile(StatePath(sessionID))
	if err != nil {
		return Summary{}, false
	}
	var sum Summary
	if json.Unmarshal(raw, &sum) != nil || sum.SessionID != sessionID {
		return Summary{}, false
	}
	if pid != 0 && sum.PID != pid {
		return Summary{}, false
	}
	if sum.Holder <= 0 || !alive(sum.Holder) {
		return Summary{}, false
	}
	return sum, true
}

func alive(pid int) bool {
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}

// AllHeldByPID scans the holder directory once and returns every live claude
// stream holder keyed by its child pid. Callers enumerating multiple sessions
// use this once instead of scanning Dir() per process.
func AllHeldByPID() map[int]Summary {
	out := map[int]Summary{}
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !uuidLike(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(Dir(), entry.Name()))
		if err != nil {
			continue
		}
		var doc struct {
			Summary
			Agent string `json:"agent"`
		}
		if json.Unmarshal(raw, &doc) != nil || doc.Agent != "" || doc.SessionID != id || doc.PID <= 0 {
			continue
		}
		if doc.Holder <= 0 || !alive(doc.Holder) {
			continue
		}
		out[doc.PID] = doc.Summary
	}
	return out
}

// HeldByPID finds a live claude stream holder keeping pid, whatever
// conversation id it currently holds. After /clear inside the same process,
// /proc/<pid>/cmdline still carries the initial --session-id while the holder's
// state file has moved to the new conversation id.
func HeldByPID(pid int) (Summary, bool) {
	if pid <= 0 {
		return Summary{}, false
	}
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return Summary{}, false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !uuidLike(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(Dir(), entry.Name()))
		if err != nil {
			continue
		}
		var doc struct {
			Summary
			Agent string `json:"agent"`
		}
		if json.Unmarshal(raw, &doc) != nil || doc.Agent != "" || doc.SessionID != id || doc.PID != pid {
			continue
		}
		if doc.Holder <= 0 || !alive(doc.Holder) {
			continue
		}
		return doc.Summary, true
	}
	return Summary{}, false
}

// OneShot says whether a claude process is a run of its own rather than a
// session. A `-p` is a one-off question, an SDK reviewer, a script — unless a
// holder keeps it: then it is a session of the panel on the stream.
func OneShot(pid int, args []string) bool {
	return OneShotWithHeld(pid, args, nil)
}

// OneShotWithHeld is OneShot using a pre-scanned AllHeldByPID map when non-nil
// so callers scanning many processes do not re-read Dir() per pid.
func OneShotWithHeld(pid int, args []string, heldByPID map[int]Summary) bool {
	print := false
	for _, a := range args {
		if a == "-p" || a == "--print" {
			print = true
			break
		}
	}
	if !print {
		return false
	}
	id := ""
	for i, a := range args {
		switch {
		case (a == "--session-id" || a == "--resume") && i+1 < len(args):
			id = args[i+1]
		case strings.HasPrefix(a, "--session-id="):
			id = strings.TrimPrefix(a, "--session-id=")
		case strings.HasPrefix(a, "--resume="):
			id = strings.TrimPrefix(a, "--resume=")
		}
	}
	if id == "" {
		return true
	}
	if heldByPID != nil {
		_, held := heldByPID[pid]
		return !held
	}
	if _, held := Held(id, pid); held {
		return false
	}
	// After /clear inside the same process, /proc/<pid>/cmdline keeps the
	// initial --session-id while the holder's state file moved to the new id.
	_, held := HeldByPID(pid)
	return !held
}
