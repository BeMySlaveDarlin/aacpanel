// Package hostproctest stands in for the collector where a test lays out a
// reader confined to a user namespace of its own, as the executor's unit
// confines it: the collector answers on its socket what hostproc asks of a
// process, and the made-up /proc says the reader is confined.
package hostproctest

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"aacpanel/internal/seen"
)

// Confine makes the processes laid out under root those of a reader in a
// user namespace of its own, the one the executor's unit gives it.
func Confine(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "self", "uid_map"), []byte("      1000       1000          1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Ask is one question the collector was put.
type Ask struct {
	Ask   string `json:"ask"`
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Name  string `json:"name"`
}

// Collector answers from what it was told of each process.
type Collector struct {
	mu      sync.Mutex
	env     map[int]map[string]string
	cwd     map[int]string
	agyConv map[int][]string
	refused map[string]bool
	asks    []Ask
}

// Start puts a collector on a socket of its own for the rest of the test.
func Start(t *testing.T) *Collector {
	t.Helper()
	// Not t.TempDir: a directory named after a long test leaves no room in
	// the hundred-odd bytes a unix socket path may take.
	dir, err := os.MkdirTemp("", "seen")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, seen.Name)
	if len(socket) > 100 {
		t.Fatalf("a socket name %d characters long does not fit into a unix path: set a shorter TMPDIR", len(socket))
	}
	t.Setenv(seen.DirEnv, dir)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	c := &Collector{
		env:     map[int]map[string]string{},
		cwd:     map[int]string{},
		agyConv: map[int][]string{},
		refused: map[string]bool{},
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.answer(conn)
		}
	}()
	return c
}

// Env tells the collector a variable of a process.
func (c *Collector) Env(pid int, name, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.env[pid] == nil {
		c.env[pid] = map[string]string{}
	}
	c.env[pid][name] = value
}

// Cwd tells the collector the working directory of a process.
func (c *Collector) Cwd(pid int, dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cwd[pid] = dir
}

// AgyConversations tells the collector which conversation UUIDs an agy process holds.
func (c *Collector) AgyConversations(pid int, convs ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agyConv[pid] = append([]string(nil), convs...)
}

// Refuse has the collector refuse to read a variable, as one that does not
// know the question does.
func (c *Collector) Refuse(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused[name] = true
}

// Asks are the questions the collector was put, in order.
func (c *Collector) Asks() []Ask {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Ask(nil), c.asks...)
}

func (c *Collector) answer(conn net.Conn) {
	defer conn.Close()
	var q Ask
	if err := json.NewDecoder(conn).Decode(&q); err != nil {
		return
	}
	c.mu.Lock()
	c.asks = append(c.asks, q)
	if q.Ask == "agy_conversations" {
		vals := append([]string(nil), c.agyConv[q.PID]...)
		c.mu.Unlock()
		_ = json.NewEncoder(conn).Encode(map[string]any{"ok": true, "found": len(vals) > 0, "values": vals})
		return
	}
	value := c.cwd[q.PID]
	if q.Ask == "environ" {
		value = c.env[q.PID][q.Name]
	}
	refused := q.Ask == "environ" && c.refused[q.Name]
	c.mu.Unlock()
	if refused {
		_ = json.NewEncoder(conn).Encode(map[string]any{"ok": false, "error": "not a question the collector answers"})
		return
	}
	_ = json.NewEncoder(conn).Encode(map[string]any{"ok": true, "found": value != "", "value": value})
}
