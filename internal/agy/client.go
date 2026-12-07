package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"aacpanel/internal/stream"
)

// Do sends one request to the holder of an agy conversation over its Unix
// socket and returns its reply.
func Do(ctx context.Context, sessionID string, req Request) (Reply, error) {
	if !uuidLike(sessionID) {
		return Reply{}, fmt.Errorf("the session id %q is not a uuid", sessionID)
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", stream.SocketPath(sessionID))
	if err != nil {
		return Reply{}, fmt.Errorf("the agy session is not held: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(agyRequestWait(req) + 15*time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Reply{}, err
	}
	var reply Reply
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		return Reply{}, fmt.Errorf("the agy holder did not answer: %w", err)
	}
	return reply, nil
}

// Held reads the state file of an agy conversation and reports whether a live
// holder keeps it (optionally matching the agy child pid).
func Held(sessionID string, pid int) (Summary, bool) {
	if !uuidLike(sessionID) {
		return Summary{}, false
	}
	raw, err := os.ReadFile(stream.StatePath(sessionID))
	if err != nil {
		return Summary{}, false
	}
	var sum Summary
	if json.Unmarshal(raw, &sum) != nil || sum.Agent != Agent || sum.SessionID != sessionID {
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

// List returns summaries for all live agy holders in stream.Dir().
func List() []Summary {
	entries, err := os.ReadDir(stream.Dir())
	if err != nil {
		return nil
	}
	var out []Summary
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		sid, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !uuidLike(sid) {
			continue
		}
		if sum, ok := Held(sid, 0); ok {
			out = append(out, sum)
		}
	}
	return out
}

// ByName returns all live agy holders currently carrying name.
func ByName(name string) []Summary {
	var out []Summary
	for _, sum := range List() {
		if sum.Name == name {
			out = append(out, sum)
		}
	}
	return out
}

// ByConversation returns the live agy holder keeping sessionID, if any.
func ByConversation(sessionID string) (Summary, bool) {
	return Held(sessionID, 0)
}

func alive(pid int) bool {
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}

func uuidLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}
