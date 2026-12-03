package executor

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/launcher"
)

func backgroundReadOnly(target string) error {
	return fmt.Errorf("%s is a Claude Code background session: open its attachment terminal, stop it, or move it to the panel before writing", target)
}

func backgroundClaude() (string, error) {
	if path := nativeClaude(); executableFile(path) {
		return path, nil
	}
	return "", fmt.Errorf("the native Claude Code binary is not installed at %s", nativeClaude())
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// daemonConfig is the configuration directory the background service of a
// session runs under. claude keys the service by the path of the directory
// it was given, not by where the path leads: a session started at the old
// place of a home moved into a working contour is served under that place,
// and an attach or a stop naming the home of the account reaches no service
// and waits for one that never starts. The service hands each session it
// starts the directory of its job, <the path it runs under>/jobs/<id>, in
// CLAUDE_JOB_DIR: that path is taken as long as it leads to the directory the
// session runs in. A session whose environment does not say stays on its own.
func daemonConfig(s liveSession) string {
	job := environOf(s.PID, "CLAUDE_JOB_DIR")
	if !filepath.IsAbs(job) {
		return s.Config
	}
	job = filepath.Clean(job)
	jobs := filepath.Dir(job)
	if filepath.Base(job) != s.JobID || filepath.Base(jobs) != "jobs" {
		return s.Config
	}
	config := filepath.Dir(jobs)
	want, errWant := filepath.EvalSymlinks(s.Config)
	got, errGot := filepath.EvalSymlinks(config)
	if errWant != nil || errGot != nil || got != want {
		return s.Config
	}
	return config
}

func (e *Executor) backgroundAction(ctx context.Context, req action.Request) (string, error) {
	s, err := findNamedSession(req.Target)
	if err != nil {
		return "", err
	}
	if s.Kind != "bg" {
		return "", fmt.Errorf("%s is not a Claude Code background session", req.Target)
	}
	if raw, err := hex.DecodeString(s.JobID); err != nil || len(raw) != 4 {
		return "", fmt.Errorf("background session %s has no valid job id", s.Name)
	}
	binary, err := backgroundClaude()
	if err != nil {
		return "", fmt.Errorf("finding Claude Code: %w", err)
	}
	if req.Kind == action.SessionBGAttach {
		if !action.TermID(req.Terminal) {
			return "", fmt.Errorf("a background attachment needs a panel terminal id")
		}
		quote := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'" }
		command := "exec env CLAUDE_CONFIG_DIR=" + quote(daemonConfig(s)) + " " + quote(binary) + " attach " + quote(s.JobID)
		// A person drives the attachment, so it reads the terminal.
		return e.startTerm(ctx, req.Terminal, s.CWD, command, true)
	}
	if !e.restarting.take(s.Name) {
		return "", fmt.Errorf("session %s is already stopping or moving", s.Name)
	}
	defer e.restarting.give(s.Name)
	var want *project
	if req.Kind == action.SessionBGAdopt {
		if req.Project == nil || s.SessionID == "" {
			return "", fmt.Errorf("moving a background session needs its project and conversation")
		}
		copy := *req.Project
		copy.Path, copy.Session, copy.ClaudeBin, copy.ConfigDir = s.CWD, s.Name, binary, s.Config
		// The real binary takes its account explicitly. A profile wrapper may
		// choose another account from cwd, and cannot own this handover.
		copy.Launch, err = switchedLaunch(copy.Launch, launcher.TransportStream, carried{})
		if err != nil {
			return "", err
		}
		p, err := chooseProject(s.Name, &copy)
		if err != nil {
			return "", err
		}
		p.ConfigOverride = true
		want = &p
	}
	start, _ := procStart(s.PID)
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	cmd := exec.CommandContext(call, binary, "stop", s.JobID)
	cmd.Env = append(cleanEnv(os.Environ()), "CLAUDE_CONFIG_DIR="+daemonConfig(s))
	cmd.Dir = s.CWD
	out, err := cmd.CombinedOutput()
	cancel()
	if err != nil {
		return "", fmt.Errorf("claude stop %s: %w: %s", s.JobID, err, shortenLines(strings.TrimSpace(string(out))))
	}
	detail := "background session " + s.Name + " stopped"
	if text := strings.TrimSpace(string(out)); text != "" {
		detail += "; " + text
	}
	if want == nil {
		return detail, nil
	}
	// stop can return before the PTY host reaps its child. Resuming now would
	// put two processes on the same transcript.
	deadline := time.NewTimer(e.softWait())
	defer deadline.Stop()
	tick := time.NewTicker(e.pollEvery())
	defer tick.Stop()
	for {
		now, alive := procStart(s.PID)
		if !alive || now != start || exited(s.PID) {
			break
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("the background process has not exited; no resume was started: %w", ctx.Err())
		case <-deadline.C:
			return "", fmt.Errorf("the background process has not exited; no resume was started")
		case <-tick.C:
		}
	}
	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()
	resumed, err := e.resumeChosen(ctx, *want, action.Request{Kind: action.SessionResume, Target: s.Name,
		Resume: s.SessionID, Silent: true})
	if err != nil {
		return "", fmt.Errorf("%s; resume failed: %w", detail, err)
	}
	return detail + "; " + resumed, nil
}
