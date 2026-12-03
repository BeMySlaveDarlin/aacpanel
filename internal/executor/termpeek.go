package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"aacpanel/internal/action"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/request"
)

func (e *Executor) termPeek(ctx context.Context, id, logPath string, captureLog *action.ActLog) (string, error) {
	if !action.TermID(id) {
		return "", fmt.Errorf("invalid terminal id")
	}
	if captureLog != nil {
		if !request.ValidID(captureLog.Act) || captureLog.Step < 1 || captureLog.Step > 10 || logPath != "" {
			return "", fmt.Errorf("invalid act log")
		}
		logPath = filepath.Join(hostpaths.State(), "acts", captureLog.Act, strconv.Itoa(captureLog.Step)+".log")
	}
	target := "=" + id + ":"
	status, err := panelTmux.run(ctx, "display-message", "-p", "-t", target, "#{pane_dead}:#{pane_dead_status}:#{pane_dead_signal}")
	if err != nil {
		if _, lookup := findPanelTerm(ctx, id); errors.Is(lookup, action.ErrTermNotFound) {
			return "", lookup
		}
		return "", err
	}
	peek, err := paneExit(status)
	if err != nil {
		return "", err
	}
	capture, err := panelTmux.run(ctx, "capture-pane", "-p", "-J", "-S", "-", "-t", target)
	if err != nil {
		return "", err
	}
	capture = printed(capture, peek.Dead)
	peek.Tail, peek.Lines = request.Tail(capture), len(strings.Split(capture, "\n"))
	if logPath != "" {
		if err := saveActLog(logPath, capture+"\n"); err != nil {
			return "", err
		}
		peek.Log = logPath
	}
	data, err := json.Marshal(peek)
	return string(data), err
}

// paneExit reads how a terminal's command ended from its pane's state: dead,
// status and signal. tmux calls a pane dead once its terminal closes, and
// learns the status only when it reaps the process, a moment later: a dead
// pane with neither is a command still ending, and the next peek tells. A
// command killed by a signal has no status, and its code is the shell's for
// one, 128 and the signal.
func paneExit(state string) (action.TermPeekResult, error) {
	fields := strings.Split(strings.TrimSpace(state), ":")
	if len(fields) != 3 || (fields[0] != "0" && fields[0] != "1") {
		return action.TermPeekResult{}, fmt.Errorf("invalid terminal status %q", state)
	}
	dead, status, signal := fields[0] == "1", fields[1], fields[2]
	if !dead {
		return action.TermPeekResult{}, nil
	}
	switch {
	case status != "":
		code, err := strconv.Atoi(status)
		if err != nil {
			return action.TermPeekResult{}, fmt.Errorf("invalid terminal status %q", state)
		}
		return action.TermPeekResult{Dead: true, Status: code}, nil
	case signal != "" && signal != "0":
		code, err := strconv.Atoi(signal)
		if err != nil {
			return action.TermPeekResult{}, fmt.Errorf("invalid terminal status %q", state)
		}
		return action.TermPeekResult{Dead: true, Status: 128 + code}, nil
	}
	return action.TermPeekResult{}, nil
}

// printed is what the command of a step wrote. A pane is captured whole: the
// empty rows of the screen under the output come with it, and tmux keeps the
// pane of a finished command with a line of its own about the exit at its
// foot. Neither was printed by the command.
func printed(capture string, dead bool) string {
	lines := strings.Split(capture, "\n")
	trim := func() {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	trim()
	if dead && len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "Pane is dead (") {
		lines = lines[:len(lines)-1]
		trim()
	}
	return strings.Join(lines, "\n")
}

// Only act logs may be written through the capture action. O_NOFOLLOW keeps
// a replaced file from turning the executor into a writer elsewhere on the host.
func saveActLog(path, capture string) error {
	root := filepath.Join(hostpaths.State(), "acts")
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	parts := strings.Split(relative, string(filepath.Separator))
	if len(parts) != 2 || !request.ValidID(parts[0]) || !strings.HasSuffix(parts[1], ".log") {
		return fmt.Errorf("the capture log is not an act log")
	}
	step, err := strconv.Atoi(strings.TrimSuffix(parts[1], ".log"))
	if err != nil || step < 1 || step > 10 || parts[1] != strconv.Itoa(step)+".log" {
		return fmt.Errorf("the capture log needs a step number")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if real != dir {
		return fmt.Errorf("the capture log directory follows a symlink")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := int64(len(capture))
	if info.Size() < size {
		size = info.Size()
	}
	previous := make([]byte, int(size))
	if _, err := f.ReadAt(previous, info.Size()-size); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	// tmux can drop the head of its scrollback. Keep earlier captures and append
	// only the suffix beyond their overlap, rather than truncating the full log.
	prefix := make([]int, len(capture))
	for i, j := 1, 0; i < len(capture); i++ {
		for j > 0 && capture[i] != capture[j] {
			j = prefix[j-1]
		}
		if capture[i] == capture[j] {
			j++
		}
		prefix[i] = j
	}
	overlap := 0
	for _, c := range previous {
		for overlap > 0 && (overlap == len(capture) || c != capture[overlap]) {
			overlap = prefix[overlap-1]
		}
		if overlap < len(capture) && c == capture[overlap] {
			overlap++
		}
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	_, err = f.WriteString(capture[overlap:])
	return err
}
