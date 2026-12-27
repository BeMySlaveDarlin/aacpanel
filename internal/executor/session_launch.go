package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
)

const (
	launcherEnv       = "AACP_LAUNCHER"
	systemdRunEnv     = "AACP_SYSTEMD_RUN"
	defaultSystemdRun = "systemd-run"
)

func (e *Executor) runLauncher(ctx context.Context, p project, resume string) (launcher.Report, error) {
	if err := claudeHomed(p); err != nil {
		return launcher.Report{}, err
	}
	bin, err := launcherPath()
	if err != nil {
		return launcher.Report{}, err
	}
	name := p.RC
	if name == "" {
		name = p.Session
	}
	// The holder of a session on the stream is all its unit keeps, and the
	// unit is held to the ceilings of one session. The unit of a session in
	// tmux keeps the tmux server when this launch starts it, and with it every
	// session started on that server later: the ceilings of one would be those
	// of them all, so it gets the slice alone.
	var held hostcfg.Ceilings
	if launcher.OnStream(p.Launch) {
		held = e.memory.Session
	}
	return e.runInUnit(ctx, bin, launchFlag, "starting the session", held, launcher.Spec{
		Dir: p.Path, Session: name, Resume: resume, RanIn: p.RanIn, Launch: p.Launch,
		ClaudeBin: p.ClaudeBin, ConfigDir: p.ConfigDir, ConfigOverride: p.ConfigOverride, Parent: p.Parent, Role: p.Role, IntentKey: p.IntentKey,
		ReplaceConversation: p.ReplaceConversation, ReplaceTmux: p.ReplaceTmux, PendingFrom: p.PendingFrom,
	})
}

// claudeHomed refuses a claude start of a project the service names by its
// contour alone — a contour with no directory of its own and no claude account
// bound: claude handed no home would read ~/.claude and write its history
// into the personal account. The service refuses such a start first; this is
// the executor's own word on the request it gets.
func claudeHomed(p project) error {
	if p.Account != nil || p.ConfigDir != "" || p.Contour == "" {
		return nil
	}
	return fmt.Errorf("claude has no home for a session of %s: contour %s has no configuration directory of its own "+
		"and no claude account of it is bound to the project, and ~/.claude stands for the personal contour alone",
		p.Path, p.Contour)
}

func (e *Executor) runWindowOpener(ctx context.Context, srv tmuxServer, dir, session string) (launcher.Report, error) {
	bin, err := launcherPath()
	if err != nil {
		return launcher.Report{}, err
	}
	return e.runInUnit(ctx, bin, windowFlag, "opening the window", hostcfg.Ceilings{},
		launcher.WindowSpec{Dir: dir, Session: session, Socket: string(srv)})
}

// runTermStarter starts a terminal of the panel. The first one starts the
// tmux server of them all in its unit, so the unit gets the slice alone, as a
// session in tmux does.
func (e *Executor) runTermStarter(ctx context.Context, dir, id, command string, interactive bool) (launcher.Report, error) {
	bin, err := launcherPath()
	if err != nil {
		return launcher.Report{}, err
	}
	return e.runInUnit(ctx, bin, termFlag, "starting the terminal", hostcfg.Ceilings{},
		launcher.TermSpec{Dir: dir, Session: id, Socket: string(panelTmux), Command: command, Interactive: interactive})
}

func (e *Executor) runInUnit(ctx context.Context, bin, mode, what string, held hostcfg.Ceilings, spec any) (launcher.Report, error) {
	var rep launcher.Report
	err := e.runUnit(ctx, bin, mode, what, held, spec, &rep)
	return rep, err
}

func (e *Executor) runUnit(ctx context.Context, bin, mode, what string, held hostcfg.Ceilings, spec, report any) error {
	body, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("the task for the launcher was not built: %w", err)
	}

	env := cleanEnv(os.Environ())
	cmd := exec.CommandContext(ctx, systemdRunPath(), launchArgs(env, bin, mode, e.cores, held, e.tasks)...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(body)
	cmd.WaitDelay = time.Second
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs

	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(errs.String()); text != "" {
			return fmt.Errorf("%s: %s", what, shortenLines(text))
		}
		return fmt.Errorf("%s: %w", what, err)
	}

	if err := json.Unmarshal(out.Bytes(), report); err != nil {
		return fmt.Errorf("the launcher answer was not parsed (%q): %w",
			shortenLines(strings.TrimSpace(out.String())), err)
	}
	return nil
}

func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE") || unitEnv(kv) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func unitEnv(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	switch name {
	case "INVOCATION_ID", "JOURNAL_STREAM", "NOTIFY_SOCKET", "MANAGERPID",
		"LISTEN_FDS", "LISTEN_PID", "LISTEN_FDNAMES", "SYSTEMD_EXEC_PID":
		return true
	}
	return false
}

// launchArgs start the launcher in a unit of its own in the agents' slice
// and wait for its report. What it starts stays in the unit — the holder of a
// session on the stream, a window, the tmux server when this launch is the
// one that starts it — and inherits the cores and the ceilings the unit is
// held to.
func launchArgs(env []string, bin, mode, cores string, held hostcfg.Ceilings, tasks string) []string {
	// A one-off run leaves nothing behind it: what it started goes with the
	// unit, and the unit goes when the run outlives its time.
	oneOff := map[string]string{summaryFlag: "120s", AgyUsageFlag: "90s", agy.ModelsFlag: "90s", MoveFlag: "300s"}
	killMode := "process"
	if _, ok := oneOff[mode]; ok {
		killMode = "control-group"
	}
	args := []string{
		"--user",
		"--quiet",
		"--wait",
		"--pipe",
		"--collect",
		"--property=KillMode=" + killMode,
	}
	args = append(args, inSlice(held, tasks)...)
	args = append(args, affinity(cores)...)
	if limit, ok := oneOff[mode]; ok {
		// A one-off comes again and again — the poll of agy's quota as long
		// as the executor runs —, and systemd's lines of each start and end,
		// at info, would fill the user's journal; a failure is notice or
		// above and stays.
		args = append(args, "--property=RuntimeMaxSec="+limit, "--property=LogLevelMax=notice")
	}
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); passEnv(name) {
			args = append(args, "--setenv="+kv)
		}
	}
	return append(args, "--", bin, mode)
}

// affinity is the property that holds a unit to cores, and nothing for no
// cores: a unit started without it runs where the system puts it.
func affinity(cores string) []string {
	if cores == "" {
		return nil
	}
	return []string{"--property=CPUAffinity=" + cores}
}

const (
	launchFlag  = "-launch"
	windowFlag  = "-window"
	termFlag    = "-term"
	summaryFlag = "-summary"
)

func passEnv(name string) bool {
	switch name {
	case "DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE",
		"DBUS_SESSION_BUS_ADDRESS", "HOME", "PATH", "USER", "LOGNAME", "SHELL":
		return true
	case "LANG", "LANGUAGE":
		return true
	}
	// AGY_CLI_ are the knobs agy reads from its environment, such as the
	// threshold of its automatic compaction: the host sets them for every
	// Gemini session, and the launcher hands them on as they are.
	return strings.HasPrefix(name, "AACP_") || strings.HasPrefix(name, "LC_") ||
		strings.HasPrefix(name, "AGY_CLI_")
}

func describeConsole(rep launcher.Report) string {
	detail := "session " + rep.Session + " started"
	if rep.Intent != "" {
		detail += "; opening message: " + shortIntent(rep.Intent)
	}
	if len(rep.Leaks) > 0 {
		detail += "; WARNING: CLAUDE* leaked (" + strings.Join(rep.Leaks, ", ") +
			") — no transcript will be written"
	}
	for _, w := range rep.Warnings {
		detail += "; WARNING: " + w
	}
	return detail
}

func systemdRunPath() string {
	if p := os.Getenv(systemdRunEnv); p != "" {
		return p
	}
	return defaultSystemdRun
}

func launcherPath() (string, error) {
	if p := os.Getenv(launcherEnv); p != "" {
		return p, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("could not find our own binary to start the session: %w", err)
	}
	return self, nil
}

func shortenLines(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > 3 {
		lines = lines[:3]
	}
	return strings.Join(lines, "; ")
}

func shortIntent(text string) string {
	flat := strings.Join(strings.Fields(action.PanelWords(text)), " ")
	const max = 120
	if runes := []rune(flat); len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return flat
}
