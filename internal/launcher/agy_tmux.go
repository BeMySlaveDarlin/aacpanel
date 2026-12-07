package launcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/agy"
	"aacpanel/internal/hostcfg"
)

// agyTmuxWait bounds waiting for interactive agy to pass any workspace trust
// prompt and draw its composer in tmux. Variables for tests alone.
var (
	agyTmuxWait = 15 * time.Second
	agyTmuxPoll = 200 * time.Millisecond
)

const (
	agyPasteStart = "\x1b[200~"
	agyPasteEnd   = "\x1b[201~"
)

// AgyTmuxArgs builds the command-line arguments for an interactive agy session
// in tmux.
//
// Important protocol invariant: passing -i alongside --remote-control races
// inside agy (only one of the two takes effect). When remoteControl is true,
// -i is never emitted here; the launcher types the opening message into the
// composer after startup instead.
//
// Interactive agy's --mode flag accepts only accept-edits, auto and plan
// (passing default is ignored and leaves agy in auto). When agy.ModeDefault is
// requested, the session starts in plan mode and switches once via Shift+Tab
// after the composer appears on screen.
func AgyTmuxArgs(home, resume, model, effort, mode, intent string, remoteControl bool) []string {
	args := []string{"--gemini_dir=" + home}
	if resume != "" {
		args = append(args, "--conversation", resume)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	switch mode {
	case agy.ModePlan, agy.ModeAcceptEdits, agy.ModeAuto:
		args = append(args, "--mode", mode)
	case agy.ModeDefault:
		args = append(args, "--mode", agy.ModePlan)
	}
	if remoteControl {
		args = append(args, "--remote-control")
	} else if intent != "" {
		args = append(args, "-i", intent)
	}
	return args
}

// LaunchedAgy reports whether a tmux pane's start command (#{pane_start_command})
// was started by the panel launcher for an agy session. When convID is non-empty,
// it also requires the command to resume that conversation id.
func LaunchedAgy(startCommand, convID string) bool {
	if !Launched(startCommand) {
		return false
	}
	words := strings.Fields(startCommand)
	if len(words) < 5 {
		return false
	}
	args := words[5:]
	isAgy := filepath.Base(words[4]) == agyProgramName
	if !isAgy {
		_, isAgy = argValue(args, agyDirFlags...)
	}
	if !isAgy {
		return false
	}
	if convID == "" {
		return true
	}
	got, ok := argValue(args, "--conversation", "-r", "--resume")
	return ok && got == convID
}

// AgyTmuxEnv prepares the environment for an interactive agy session in tmux.
// It keeps the desktop session bus and host XDG_CONFIG_HOME intact while adding
// the panel identity variables (AACP_SESSION, AACP_CONTOUR) so the collector
// and executor recognize the session without writing into the agy home.
func AgyTmuxEnv(own []string, display, lang, session, contour, parent string, panelTools bool) ([]string, []string) {
	env, warns := AgySessionEnv(own, display, lang, parent, panelTools)
	hasTerm := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") {
			hasTerm = true
			break
		}
	}
	if !hasTerm {
		env = append(env, "TERM=xterm-256color")
	}
	if session != "" {
		env = append(env, AgySessionEnvName+"="+session)
	}
	if contour != "" {
		env = append(env, AgyContourEnvName+"="+contour)
	}
	slices.Sort(env)
	return env, warns
}

func runAgyTmux(ctx context.Context, spec Spec, bin string) (Report, error) {
	a := spec.Agy
	taken := takenNames()
	if spec.Parent != "" {
		taken[spec.Parent] = true
	}
	name, err := freeName(spec.Session, taken)
	if err != nil {
		return Report{}, err
	}

	toolsOn := agyToolsOn(a)
	host := hostcfg.Load()
	env, warns := AgyTmuxEnv(os.Environ(), host.Display, host.Lang, name, a.Contour, spec.Parent, toolsOn)

	specForHome := spec
	if specForHome.ConfigDir == "" {
		specForHome.ConfigDir = a.Home
	}
	intent, err := sessionMessage(specForHome, name, env, a.Intent)
	if err != nil {
		warns = append(warns, err.Error())
	}
	if warn := keepRole(specForHome, name, env); warn != "" {
		warns = append(warns, warn)
	}

	drop, dropWarns, err := writeSessionEnv(env)
	if err != nil {
		return Report{}, err
	}
	defer drop.remove()
	warns = append(warns, dropWarns...)

	opening := openingMessage(spec.IntentKey, intent)
	rc := a.RemoteControl != nil && *a.RemoteControl
	args := AgyTmuxArgs(a.Home, spec.Resume, a.Model, a.Effort, a.Mode, opening, rc)

	windowPID, startWarns, err := start(spec.Dir, name, bin, args, drop, true)
	if err != nil {
		return Report{}, err
	}
	warns = append(warns, startWarns...)

	postIntent := ""
	if rc && opening != "" {
		postIntent = opening
	}
	agent, waitWarns, err := waitAgyTmux(ctx, name, a.Mode == agy.ModeDefault, postIntent)
	if err != nil {
		return Report{}, err
	}
	warns = append(warns, waitWarns...)

	rep := Report{
		Session:      name,
		Dir:          spec.Dir,
		Konsole:      konsoleOf(agent),
		Agent:        agent,
		Warnings:     warns,
		Intent:       intent,
		Transport:    TransportTmux,
		Conversation: spec.Resume,
	}
	if rep.Konsole == 0 {
		rep.Konsole = windowPID
	}
	return rep, nil
}

// waitAgyTmux watches a freshly started agy tmux pane until it is ready for
// interaction. Keys are sent only after reading the tmux screen and recognizing
// the exact prompt: workspace trust confirmation, Shift+Tab from plan to ask
// (default) mode, and the opening message when Remote Control prevented -i.
func waitAgyTmux(ctx context.Context, name string, wantDefaultMode bool, postIntent string) (int, []string, error) {
	defer releasePane(name)

	var warns []string
	deadline := time.Now().Add(agyTmuxWait)
	tmuxBin := tool(tmuxEnv, "tmux")
	target := paneTarget(name)

	agent := 0
	trustSent := false
	modeSwitched := !wantDefaultMode
	modeSent := false
	intentSent := postIntent == ""

	for {
		if err := paneEnded(name); err != nil {
			return 0, nil, err
		}
		if agent == 0 {
			agent = agyPanePID(tmuxBin, target)
		}
		if screen, ok := captureTmuxPane(tmuxBin, target); ok {
			if trust, isTrust := agy.ParseTrustDialog(screen); !trustSent && isTrust && trust.Cursor == 1 {
				if err := exec.Command(tmuxBin, "send-keys", "-t", target, "Enter").Run(); err != nil {
					warns = append(warns, fmt.Sprintf("workspace trust dialog was not confirmed: %v", err))
				}
				trustSent = true
			} else if agy.ComposerOnScreen(screen) {
				if !modeSwitched {
					if mode, _, _, statusOK := agy.ParseStatusBar(screen); statusOK && mode == agy.ModePlan {
						if !modeSent {
							if err := exec.Command(tmuxBin, "send-keys", "-t", target, "BTab").Run(); err != nil {
								warns = append(warns, fmt.Sprintf("ask permission mode was not selected: %v", err))
								modeSwitched = true
							} else {
								modeSent = true
							}
						}
					} else {
						modeSwitched = true
					}
				}
				if modeSwitched && !intentSent {
					if err := sendAgyComposerMessage(tmuxBin, target, postIntent); err != nil {
						warns = append(warns, fmt.Sprintf("opening message was not typed into the composer: %v", err))
					}
					intentSent = true
				}
				if modeSwitched && intentSent && agent > 0 {
					return agent, warns, nil
				}
			}
		}

		if !time.Now().Before(deadline) {
			if agent == 0 {
				return 0, nil, fmt.Errorf("agy session %s did not start in tmux within %s", name, agyTmuxWait)
			}
			if !modeSwitched {
				warns = append(warns, "agy stayed in plan mode at startup: its composer did not appear in time to switch to ask mode")
			}
			if !intentSent {
				warns = append(warns, "the opening message was not sent yet: agy did not reach its composer in time — check the Terminal tab")
			}
			return agent, warns, nil
		}
		select {
		case <-ctx.Done():
			return 0, nil, fmt.Errorf("agy session %s did not start: the action ran out of time", name)
		case <-time.After(agyTmuxPoll):
		}
	}
}

func agyPanePID(tmuxBin, target string) int {
	out, err := exec.Command(tmuxBin, "list-panes", "-t", target, "-F", "#{pane_pid}").Output()
	if err != nil {
		return 0
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(first))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func captureTmuxPane(tmuxBin, target string) (string, bool) {
	out, err := exec.Command(tmuxBin, "capture-pane", "-p", "-t", target).Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

func sendAgyComposerMessage(tmuxBin, target, text string) error {
	payload := agyPasteStart + strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n") + agyPasteEnd
	if err := exec.Command(tmuxBin, "send-keys", "-t", target, "-l", "--", payload).Run(); err != nil {
		return err
	}
	return exec.Command(tmuxBin, "send-keys", "-t", target, "Enter").Run()
}
