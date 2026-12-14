package agy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/mcp"
)

var (
	bgPollInterval = 2 * time.Second
	procRoot       = "/proc"
)

type procStat struct {
	state string
	ppid  int
	pgrp  int
	sid   int
}

type mcpCmd struct {
	command string
	real    string
	args    []string
}

type fileSig struct {
	path    string
	exists  bool
	modUnix int64
	size    int64
}

type mcpMatcher struct {
	home       string
	specCmds   []mcpCmd
	mu         sync.Mutex
	cachedSigs []fileSig
	cachedCmds []mcpCmd
	loaded     bool
}

func newMCPMatcher(home string, specServers []MCPServer) *mcpMatcher {
	var specCmds []mcpCmd
	for _, s := range specServers {
		if cmd := buildMCPCmd(s.Command, s.Args); cmd.command != "" {
			specCmds = append(specCmds, cmd)
		}
	}
	return &mcpMatcher{
		home:     home,
		specCmds: specCmds,
	}
}

func resolvePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	return p
}

func buildMCPCmd(command string, args []string) mcpCmd {
	cmd := resolvePath(command)
	if cmd == "" {
		return mcpCmd{}
	}
	real := ""
	if strings.Contains(cmd, "/") {
		clean := filepath.Clean(cmd)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			real = resolved
		}
	}
	return mcpCmd{
		command: cmd,
		real:    real,
		args:    slices.Clone(args),
	}
}

func (m *mcpMatcher) commands() []mcpCmd {
	if m == nil {
		return nil
	}
	if m.home == "" {
		return m.specCmds
	}

	sigs, cfgPaths := m.statConfigs()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loaded && slices.Equal(m.cachedSigs, sigs) {
		return m.cachedCmds
	}

	cmds := make([]mcpCmd, 0, len(m.specCmds)+len(cfgPaths)*2)
	cmds = append(cmds, m.specCmds...)
	for _, path := range cfgPaths {
		cmds = append(cmds, parseMCPConfigFile(path)...)
	}
	m.cachedSigs = sigs
	m.cachedCmds = cmds
	m.loaded = true
	return cmds
}

func (m *mcpMatcher) statConfigs() ([]fileSig, []string) {
	mainPath := filepath.Join(m.home, "config", "mcp_config.json")
	pluginsDir := filepath.Join(m.home, "config", "plugins")

	var paths []string
	sigs := []fileSig{
		statSig(mainPath),
		statSig(pluginsDir),
	}
	paths = append(paths, mainPath)

	entries, err := os.ReadDir(pluginsDir)
	if err == nil {
		var pluginFiles []string
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			pluginFiles = append(pluginFiles, filepath.Join(pluginsDir, e.Name(), "mcp_config.json"))
		}
		sort.Strings(pluginFiles)
		for _, p := range pluginFiles {
			sigs = append(sigs, statSig(p))
			paths = append(paths, p)
		}
	}
	return sigs, paths
}

func statSig(path string) fileSig {
	info, err := os.Stat(path)
	if err != nil {
		return fileSig{path: path}
	}
	return fileSig{
		path:    path,
		exists:  true,
		modUnix: info.ModTime().UnixNano(),
		size:    info.Size(),
	}
}

func parseMCPConfigFile(path string) []mcpCmd {
	raw, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command  string   `json:"command"`
			Args     []string `json:"args"`
			Disabled bool     `json:"disabled"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return nil
	}
	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []mcpCmd
	for _, name := range names {
		srv := cfg.MCPServers[name]
		if srv.Disabled {
			continue
		}
		if cmd := buildMCPCmd(srv.Command, srv.Args); cmd.command != "" {
			out = append(out, cmd)
		}
	}
	return out
}

func readProcStat(root string, pid int) (procStat, bool) {
	raw, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return procStat{}, false
	}
	line := string(raw)
	i := strings.LastIndex(line, ")")
	if i < 0 {
		return procStat{}, false
	}
	fields := strings.Fields(line[i+1:])
	if len(fields) < 4 {
		return procStat{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgrp, err2 := strconv.Atoi(fields[2])
	sid, err3 := strconv.Atoi(fields[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return procStat{}, false
	}
	return procStat{
		state: fields[0],
		ppid:  ppid,
		pgrp:  pgrp,
		sid:   sid,
	}, true
}

func readProcCmdline(root string, pid int) ([]string, bool) {
	raw, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, false
	}
	trimmed := strings.TrimRight(string(raw), "\x00")
	if trimmed == "" {
		return nil, true
	}
	return strings.Split(trimmed, "\x00"), true
}

func directChildren(root string, parentPID int) ([]int, bool) {
	if _, ok := readProcStat(root, parentPID); !ok {
		return nil, false
	}
	taskDir := filepath.Join(root, strconv.Itoa(parentPID), "task")
	if entries, err := os.ReadDir(taskDir); err == nil {
		var out []int
		seen := map[int]bool{}
		sawChildrenFile := false
		for _, e := range entries {
			raw, err := os.ReadFile(filepath.Join(taskDir, e.Name(), "children"))
			if err != nil {
				continue
			}
			sawChildrenFile = true
			for _, field := range strings.Fields(string(raw)) {
				pid, err := strconv.Atoi(field)
				if err == nil && pid > 0 && !seen[pid] {
					seen[pid] = true
					out = append(out, pid)
				}
			}
		}
		if sawChildrenFile {
			return out, true
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, false
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if st, ok := readProcStat(root, pid); ok && st.ppid == parentPID {
			out = append(out, pid)
		}
	}
	return out, true
}

func cmdMatches(got, want, wantReal string) bool {
	got = strings.TrimSpace(got)
	want = strings.TrimSpace(want)
	if got == "" || want == "" {
		return false
	}
	if got == want {
		return true
	}
	if !strings.Contains(want, "/") {
		return filepath.Base(got) == want
	}
	cleanGot := filepath.Clean(got)
	cleanWant := filepath.Clean(want)
	if cleanGot == cleanWant {
		return true
	}
	if wantReal != "" {
		if cleanGot == wantReal {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(cleanGot); err == nil && resolved == wantReal {
			return true
		}
	}
	return false
}

func isPanelMCP(argv []string, selfExe, selfReal string) bool {
	if len(argv) < 2 {
		return false
	}
	isExec := cmdMatches(argv[0], "aacpanel-exec", "") ||
		(selfExe != "" && cmdMatches(argv[0], selfExe, selfReal))
	return isExec && slices.Contains(argv[1:], mcp.Flag)
}

func matchMCPCmd(argv []string, c mcpCmd) bool {
	if len(argv) >= 1 && cmdMatches(argv[0], c.command, c.real) && slices.Equal(argv[1:], c.args) {
		return true
	}
	// Scripts started with a shebang prepend the interpreter at argv[0].
	if len(argv) >= 2 && cmdMatches(argv[1], c.command, c.real) && slices.Equal(argv[2:], c.args) {
		return true
	}
	return false
}

func isMCPChild(argv []string, childStat, agyStat procStat, cmds []mcpCmd, selfExe, selfReal string) bool {
	if len(argv) == 0 {
		return false
	}
	// Stdio MCP servers inherit agy acp's session, whereas unsandboxed shell
	// commands run on a PTY in a new session.
	if agyStat.sid > 0 && childStat.sid != agyStat.sid {
		return false
	}
	if isPanelMCP(argv, selfExe, selfReal) {
		return true
	}
	for _, c := range cmds {
		if matchMCPCmd(argv, c) {
			return true
		}
	}
	return false
}

// countBgProcsFrom counts live non-MCP direct children of agyPID.
// Checking direct children suffices: any live non-MCP descendant in agy acp's
// tree sits under a live non-MCP direct child (Linux reparents children before
// a process becomes a zombie), while excluding an MCP server at the root skips
// its entire subtree.
func countBgProcsFrom(root string, agyPID int, matcher *mcpMatcher, selfExe, selfReal string) (int, bool) {
	if agyPID <= 0 {
		return 0, false
	}
	agyStat, ok := readProcStat(root, agyPID)
	if !ok || agyStat.state == "Z" || agyStat.state == "X" {
		return 0, false
	}
	children, ok := directChildren(root, agyPID)
	if !ok {
		return 0, false
	}
	var cmds []mcpCmd
	if len(children) > 0 {
		cmds = matcher.commands()
	}
	count := 0
	for _, cpid := range children {
		st, ok := readProcStat(root, cpid)
		if !ok || st.ppid != agyPID || st.state == "Z" || st.state == "X" {
			continue
		}
		argv, ok := readProcCmdline(root, cpid)
		if !ok || !isMCPChild(argv, st, agyStat, cmds, selfExe, selfReal) {
			count++
		}
	}
	return count, true
}
