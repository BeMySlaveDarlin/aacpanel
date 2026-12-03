// Package seen asks the collector on the host what the executor cannot see
// for itself: what a conversation says, closed to it by the sandbox of its
// unit, and a few fields of a process, closed to it by the user namespace
// the same sandbox puts it in. The collector answers each request once, on a
// socket PID 1 binds for it (aacpanel-agent@.socket): AppArmor on Ubuntu
// 23.10 and later refuses a reader in a user namespace of its own a connect to
// a socket bound from inside the mount namespace of a sandboxed unit, which
// the collector is.
package seen

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	// DirEnv names the directory of the socket, for a test.
	DirEnv = "AACP_SEEN_DIR"
	// Name is the socket the collector answers on.
	Name = "seen.sock"

	// UnitDir is where the socket unit binds the socket.
	UnitDir = "/run/aacpanel-seen"

	maxReply = 4 << 10
)

// dirs are where the socket may be, in order: where the socket unit binds it,
// and the runtime directory of the collector, where a collector the unit
// handed none binds it itself — one older than the unit, until the update
// puts the unit in place.
var dirs = []string{UnitDir, "/run/aacpanel-agent"}

// Socket is where the collector answers: the first of dirs that has the
// socket, or the first of them when none has.
func Socket() string {
	if dir := os.Getenv(DirEnv); dir != "" {
		return filepath.Join(dir, Name)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, Name)); err == nil {
			return filepath.Join(dir, Name)
		}
	}
	return filepath.Join(dirs[0], Name)
}

// Ask sends one request to the collector and reads its one reply into reply.
func Ask(socket string, timeout time.Duration, req, reply any) error {
	conn, err := net.DialTimeout("unix", socket, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}

	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := conn.Write(body); err != nil {
		return err
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
	return json.NewDecoder(io.LimitReader(conn, maxReply)).Decode(reply)
}
