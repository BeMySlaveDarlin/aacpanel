// Package seen asks the collector on the host what the executor cannot see
// for itself: what a conversation says, closed to it by the sandbox of its
// unit, and a few fields of a process, closed to it by the user namespace
// the same sandbox puts it in. The collector answers each request on a
// socket in its runtime directory, once.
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
	// DirEnv names the runtime directory of the collector, for a test.
	DirEnv = "AACP_SEEN_DIR"
	// Name is the socket the collector answers on.
	Name = "seen.sock"

	dirDefault = "/run/aacpanel-agent"
	maxReply   = 4 << 10
)

// Socket is where the collector answers.
func Socket() string {
	dir := os.Getenv(DirEnv)
	if dir == "" {
		dir = dirDefault
	}
	return filepath.Join(dir, Name)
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
