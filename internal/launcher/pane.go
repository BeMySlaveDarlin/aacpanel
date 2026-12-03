package launcher

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// paneWait bounds how long a claude in tmux has to live through its start; a
// variable for the tests alone.
var paneWait = startWait

// startLines is how many of the last lines a pane that ended at its start
// showed its refusal carries. They go on one line: the executor keeps the
// first lines of what the launcher says, and the reason is at the end.
const startLines = 8

// deadPaneLine opens the line tmux writes into a pane it keeps after its
// process ended; the refusal says the same in its own words.
const deadPaneLine = "Pane is dead ("

func paneTarget(name string) string { return "=" + name + ":" }

// waitPane waits for the claude of a session in tmux to live through its
// start. claude writes the file of its session, sessions/<pid>.json, once its
// setup screens are past — the check of the connection is one of them — and a
// claude that ends on one of them never writes it. Until then the pane is held
// by remain-on-exit, set in the command that makes the session: a process that
// ends leaves what it printed, and the start is refused with its last lines.
// A claude still up when the wait is over has started all the same: it may
// stand at a question of its setup, for a person to answer. Either way the
// window gets its option back.
func waitPane(ctx context.Context, name string) (int, error) {
	agent, err := watchPane(ctx, name)
	releasePane(name)
	if err != nil {
		return 0, err
	}
	// A process that ended before the option went is held all the same.
	if err := paneEnded(name); err != nil {
		return 0, err
	}
	return agent, nil
}

func watchPane(ctx context.Context, name string) (int, error) {
	deadline := time.Now().Add(paneWait)
	agent := 0
	for {
		if err := paneEnded(name); err != nil {
			return 0, err
		}
		if agent == 0 {
			agent, _ = namedAgent(name)
		}
		if agent != 0 {
			if _, ok := liveFile(agent); ok {
				return agent, nil
			}
		}
		if !time.Now().Before(deadline) {
			if agent == 0 {
				return 0, noAgent(name, paneWait)
			}
			return agent, nil
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("session %s did not start: the action ran out of time", name)
		case <-time.After(startPoll):
		}
	}
}

// releasePane gives the window of a session the remain-on-exit it had before
// the launch held it. A session gone by now has nothing to give back, and an
// option left behind only keeps a dead pane in sight.
func releasePane(name string) {
	_ = exec.Command(tool(tmuxEnv, "tmux"), "set-option", "-wu", "-t", paneTarget(name), "remain-on-exit").Run()
}

// paneEnded refuses the start of a session whose pane's process has ended,
// with the last lines the pane showed, and takes the session away: held, it
// would stay on the list dead. A session gone altogether refuses it too, with
// nothing left to show.
func paneEnded(name string) error {
	tmuxBin := tool(tmuxEnv, "tmux")
	out, err := exec.Command(tmuxBin, "list-panes", "-t", paneTarget(name),
		"-F", "#{pane_dead}:#{pane_dead_status}:#{pane_dead_signal}").Output()
	if err != nil {
		return fmt.Errorf("session %s did not start: its tmux session is gone, and what claude showed with it", name)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	state := strings.Split(first, ":")
	if state[0] != "1" {
		return nil
	}
	how := "ended"
	switch {
	case len(state) > 2 && state[2] != "" && state[2] != "0":
		how = "was killed by signal " + state[2]
	case len(state) > 1 && state[1] != "":
		how = "ended with status " + state[1]
	}
	screen, err := exec.Command(tmuxBin, "capture-pane", "-p", "-J", "-t", paneTarget(name), "-S", "-").Output()
	// The pane is read: the session goes, or it stays on the list dead.
	_ = exec.Command(tmuxBin, "kill-session", "-t", "="+name).Run()
	if err != nil {
		return fmt.Errorf("session %s did not start: claude %s at its start, and its screen could not be read: %w", name, how, err)
	}
	said := lastLines(string(screen), startLines)
	if said == "" {
		return fmt.Errorf("session %s did not start: claude %s at its start and showed nothing", name, how)
	}
	return fmt.Errorf("session %s did not start: claude %s at its start; its screen ended with: %s", name, how, said)
}

// lastLines are the last n lines of a screen that hold anything, but the line
// tmux adds to a dead pane, on one line.
func lastLines(screen string, n int) string {
	var lines []string
	for _, line := range strings.Split(screen, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || strings.HasPrefix(line, deadPaneLine) {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}
