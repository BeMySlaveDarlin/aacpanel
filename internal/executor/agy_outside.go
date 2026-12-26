package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"aacpanel/internal/agy"
	"aacpanel/internal/hostproc"
)

// agyHelperSubcommands mirrors agent/ctx.py AGY_HELPERS: short-lived CLI
// subcommands that never run a conversation.
var agyHelperSubcommands = map[string]bool{
	"usage": true, "models": true, "login": true, "logout": true, "update": true,
	"remote-control": true, "conversations": true, "help": true, "version": true, "auth": true,
}

// agyOutsideClose ends a Gemini (agy) process started outside the panel. It
// verifies that the candidate process is an agy binary owned by this user and
// actively holds the named conversation, refuses when zero or multiple
// candidates match, sends SIGTERM through e.signal (preserving ancestor
// protection), and waits for exit without ever escalating to SIGKILL.
func (e *Executor) agyOutsideClose(ctx context.Context, target, conversation string) (string, error) {
	if conversation == "" {
		return "", fmt.Errorf("closing an outside Gemini session needs its conversation id")
	}
	if sum, ok := agy.ByConversation(conversation); ok {
		return "", fmt.Errorf("conversation %s is held by panel session %s, not outside the panel", conversation, sum.Name)
	}
	if ts, ok := agyTmuxByConversation(conversation); ok {
		return "", fmt.Errorf("conversation %s runs in panel tmux session %s, not outside the panel", conversation, ts.Name)
	}
	pids, err := findOutsideAgy(conversation)
	if err != nil {
		return "", err
	}
	if len(pids) == 0 {
		return "", fmt.Errorf("no outside Gemini process holds conversation %s: nothing was closed", conversation)
	}
	if len(pids) > 1 {
		names := make([]string, len(pids))
		for i, pid := range pids {
			names[i] = strconv.Itoa(pid)
		}
		return "", fmt.Errorf("found %d outside Gemini processes holding conversation %s (pids %s): refusing to close any of them",
			len(pids), conversation, strings.Join(names, ", "))
	}
	pid := pids[0]
	if err := e.checkCloseHome(procCwd(pid), target, "", isHelperID(conversation), false); err != nil {
		return "", err
	}
	if err := e.signal(pid, syscall.SIGTERM); err != nil {
		return "", fmt.Errorf("could not send TERM to Gemini process %d of session %s: %w", pid, target, err)
	}
	if e.waitGone(ctx, pid, e.softWait()) {
		return fmt.Sprintf("outside Gemini session %s (pid %d) closed gracefully; the conversation stays in the archive", target, pid), nil
	}
	return "", fmt.Errorf("outside Gemini session %s did not close within %s: process %d is still alive", target, e.softWait(), pid)
}

func findOutsideAgy(conversation string) ([]int, error) {
	root := procDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading /proc: %w", err)
	}
	heldPIDs := map[int]bool{}
	for _, s := range agy.List() {
		if s.PID > 0 {
			heldPIDs[s.PID] = true
		}
		if s.Holder > 0 {
			heldPIDs[s.Holder] = true
		}
	}
	for _, ts := range allAgyTmuxSessions() {
		if ts.PID > 0 {
			heldPIDs[ts.PID] = true
		}
	}
	uid := uint32(os.Getuid())
	var matches []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || heldPIDs[pid] {
			continue
		}
		pdir := filepath.Join(root, entry.Name())
		info, err := os.Stat(pdir)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(pdir, "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != agy.Agent {
			continue
		}
		args, err := procArgs(pid)
		if err != nil || len(args) == 0 {
			continue
		}
		if agyHelperSubcommands[agySubcommand(args[1:])] {
			continue
		}
		home := agyDirArg(pid, args[1:], procCwd(pid))
		convs := hostproc.AgyConversations(root, pid, home)
		if slices.Contains(convs, conversation) {
			matches = append(matches, pid)
		}
	}
	slices.Sort(matches)
	return matches, nil
}

// agyDirArg is the data directory of an agy process: the one its arguments
// hand it (expanding ~ against the process's HOME via the collector and then
// our own, and resolving relative paths against cwd), or <HOME>/.gemini.
func agyDirArg(pid int, args []string, cwd string) string {
	found := agyDir(args)
	home := ""
	if pid > 0 {
		home = hostproc.Getenv(procDir(), pid, "HOME")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if found == "" {
		if home == "" {
			return ""
		}
		return filepath.Clean(filepath.Join(home, ".gemini"))
	}
	if found == "~" && home != "" {
		found = home
	} else if strings.HasPrefix(found, "~/") && home != "" {
		found = filepath.Join(home, found[2:])
	}
	if !filepath.IsAbs(found) && cwd != "" && filepath.IsAbs(cwd) {
		found = filepath.Join(cwd, found)
	}
	return filepath.Clean(found)
}
