package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/stream"
)

func writeFakeProc(t *testing.T, root string, pid int, comm string, state string, ppid, pgrp, sid int, argv []string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	statLine := strconv.Itoa(pid) + " (" + comm + ") " + state + " " +
		strconv.Itoa(ppid) + " " + strconv.Itoa(pgrp) + " " + strconv.Itoa(sid) + " 0 0 0 0\n"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(statLine), 0o644); err != nil {
		t.Fatal(err)
	}
	var cmd bytesJoin
	cmd.writeArgs(argv)
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), cmd.buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

type bytesJoin struct {
	buf []byte
}

func (b *bytesJoin) writeArgs(argv []string) {
	for _, a := range argv {
		b.buf = append(b.buf, a...)
		b.buf = append(b.buf, 0)
	}
}

func writeTaskChildren(t *testing.T, root string, pid int, tids map[int][]int) {
	t.Helper()
	for tid, kids := range tids {
		tdir := filepath.Join(root, strconv.Itoa(pid), "task", strconv.Itoa(tid))
		if err := os.MkdirAll(tdir, 0o755); err != nil {
			t.Fatal(err)
		}
		var parts []string
		for _, k := range kids {
			parts = append(parts, strconv.Itoa(k))
		}
		if err := os.WriteFile(filepath.Join(tdir, "children"), []byte(strings.Join(parts, " ")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func waitSummary(t *testing.T, sid string, desc string, pred func(Summary) bool) Summary {
	t.Helper()
	path := stream.StatePath(sid)
	deadline := time.Now().Add(5 * time.Second)
	var last Summary
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			var sum Summary
			if json.Unmarshal(raw, &sum) == nil {
				last = sum
				if pred(sum) {
					return sum
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for summary (%s); last=%+v", desc, last)
	return last
}

func TestHolderBgProcsTracksFakeChildAndExcludesMCP(t *testing.T) {
	oldInterval := bgPollInterval
	bgPollInterval = 25 * time.Millisecond
	t.Cleanup(func() { bgPollInterval = oldInterval })

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "bg.pid")

	rig := startFakeHolder(t, func(s *Spec) {
		cfgDir := filepath.Join(s.Home, "config")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := map[string]any{
			"mcpServers": map[string]any{
				"custom": map[string]any{
					"command": self,
					"args":    []string{"--fake-mcp-srv", "db1"},
				},
			},
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}, "FAKE_SPAWN_MCP=1", "FAKE_BG_PID_FILE="+pidFile)

	initial := waitSummary(t, rig.sid, "initial bgProcs=0 with MCP children", func(s Summary) bool {
		return s.BgProcs != nil && *s.BgProcs == 0 && s.BgClearAt != nil
	})
	if *initial.BgProcs != 0 || initial.BgClearAt == nil {
		t.Fatalf("initial bg summary = (%v, %v)", initial.BgProcs, initial.BgClearAt)
	}

	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "spawn_bg"}); err != nil || !rep.OK {
		t.Fatalf("send spawn_bg: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	live := waitSummary(t, rig.sid, "bgProcs=1 while child lives", func(s Summary) bool {
		return s.BgProcs != nil && *s.BgProcs == 1 && s.BgClearAt == nil
	})
	if *live.BgProcs != 1 || live.BgClearAt != nil {
		t.Fatalf("live bg summary = (%v, %v)", live.BgProcs, live.BgClearAt)
	}

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	bgPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || bgPID <= 0 {
		t.Fatalf("invalid bg pid %q: %v", rawPID, err)
	}
	if err := syscall.Kill(bgPID, syscall.SIGTERM); err != nil {
		t.Fatalf("kill bg child %d: %v", bgPID, err)
	}

	cleared := waitSummary(t, rig.sid, "bgProcs=0 after child exits without new turn", func(s Summary) bool {
		return s.BgProcs != nil && *s.BgProcs == 0 && s.BgClearAt != nil && s.BgClearAt.After(*initial.BgClearAt)
	})
	if *cleared.BgProcs != 0 || cleared.BgClearAt == nil || !cleared.BgClearAt.After(*initial.BgClearAt) {
		t.Fatalf("cleared = %+v, initial clear = %v", cleared, initial.BgClearAt)
	}
}

func TestCountBgProcsFromFiltersMCPAndReadsBothProcPaths(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	realSrv := filepath.Join(binDir, "real-mcp")
	linkSrv := filepath.Join(binDir, "link-mcp")
	if err := os.WriteFile(realSrv, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSrv, linkSrv); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(home, "config", "plugins", "p1"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainCfg := map[string]any{
		"mcpServers": map[string]any{
			"shebang": map[string]any{
				"command": "npx",
				"args":    []string{"-y", "@example/mcp"},
			},
			"symlinked": map[string]any{
				"command": linkSrv,
				"args":    []string{"--stdio"},
			},
			"turned_off": map[string]any{
				"command":  "/usr/bin/disabled-mcp",
				"args":     []string{"--serve"},
				"disabled": true,
			},
		},
	}
	rawMain, _ := json.Marshal(mainCfg)
	if err := os.WriteFile(filepath.Join(home, "config", "mcp_config.json"), rawMain, 0o600); err != nil {
		t.Fatal(err)
	}
	pluginCfg := map[string]any{
		"mcpServers": map[string]any{
			"plug": map[string]any{
				"command": "/opt/tools/plug-mcp",
				"args":    []string{"serve"},
			},
		},
	}
	rawPlug, _ := json.Marshal(pluginCfg)
	if err := os.WriteFile(filepath.Join(home, "config", "plugins", "p1", "mcp_config.json"), rawPlug, 0o600); err != nil {
		t.Fatal(err)
	}

	matcher := newMCPMatcher(home, []MCPServer{{
		Name:    "fallback",
		Command: "/usr/local/bin/spec-mcp",
		Args:    []string{"--port", "0"},
	}})

	const agyPID = 2000
	const agySID = 1990
	const selfExe = "/tmp/holder-bin"

	root := t.TempDir()
	writeFakeProc(t, root, agyPID, "agy", "S", 1990, agyPID, agySID, []string{"agy", "acp"})
	// Panel MCP server and grandchildren under it -> excluded.
	writeFakeProc(t, root, 2001, "aacpanel-exec", "S", agyPID, agyPID, agySID, []string{"/usr/local/bin/aacpanel-exec", "-mcp"})
	writeFakeProc(t, root, 2101, "child-of-mcp", "S", 2001, 2001, agySID, []string{"sleep", "99"})
	// Shebang-wrapped MCP server (node /usr/bin/npx -y @example/mcp) -> excluded.
	writeFakeProc(t, root, 2002, "node", "S", agyPID, agyPID, agySID, []string{"node", "/usr/bin/npx", "-y", "@example/mcp"})
	// Symlink-resolved MCP server -> excluded.
	writeFakeProc(t, root, 2003, "real-mcp", "S", agyPID, agyPID, agySID, []string{realSrv, "--stdio"})
	// Plugin MCP server -> excluded.
	writeFakeProc(t, root, 2004, "plug-mcp", "S", agyPID, agyPID, agySID, []string{"/opt/tools/plug-mcp", "serve"})
	// Spec fallback MCP server -> excluded.
	writeFakeProc(t, root, 2005, "spec-mcp", "S", agyPID, agyPID, agySID, []string{"/usr/local/bin/spec-mcp", "--port", "0"})
	// Zombie child -> ignored.
	writeFakeProc(t, root, 2006, "sh", "Z", agyPID, agyPID, agySID, []string{"sh", "-c", "true"})
	// Disabled MCP server -> counted because disabled entries are not running MCP servers.
	writeFakeProc(t, root, 2007, "disabled-mcp", "S", agyPID, agyPID, agySID, []string{"/usr/bin/disabled-mcp", "--serve"})
	// Ordinary background command -> counted.
	writeFakeProc(t, root, 2008, "sleep", "S", agyPID, 2008, agySID, []string{"sleep", "60"})
	// Unsandboxed PTY command running aacpanel-exec -mcp in its own session -> NOT excluded.
	writeFakeProc(t, root, 2009, "aacpanel-exec", "S", agyPID, 2009, 2009, []string{"/usr/local/bin/aacpanel-exec", "-mcp"})

	// Fallback scan (no task/*/children).
	count, ok := countBgProcsFrom(root, agyPID, matcher, selfExe, selfExe)
	if !ok || count != 3 {
		t.Fatalf("fallback count = (%d, %v), want (3, true)", count, ok)
	}

	// Fast path via task/*/children (add a thread with all child PIDs).
	writeTaskChildren(t, root, agyPID, map[int][]int{
		agyPID: {2001, 2002, 2003, 2004, 2005, 2006, 2007, 2008, 2009},
		2010:   {2008}, // duplicate pid across threads should be counted once
	})
	count, ok = countBgProcsFrom(root, agyPID, matcher, selfExe, selfExe)
	if !ok || count != 3 {
		t.Fatalf("task/children count = (%d, %v), want (3, true)", count, ok)
	}

	// Missing agy process reports ok=false rather than falsely claiming 0.
	if c, ok := countBgProcsFrom(root, 999999, matcher, selfExe, selfExe); ok || c != 0 {
		t.Fatalf("missing agy process = (%d, %v), want (0, false)", c, ok)
	}
}
