package launcher

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/agy"
)

const sanitizedAgyTrustScreen = `Accessing workspace:

/srv/proj/app

Do you trust the contents of this project?

Antigravity CLI requires permission to read, edit, and execute files here.

> Yes, I trust this folder
  No, exit

  ↑/↓ Navigate · enter Confirm
                                                                          plan · Gemini 4 Neon · low`

const sanitizedAgyComposerPlan = `
────────────────────────────────────────────────────────────────────────────────────────────────────
> Plan mode: research & plan only (shift+tab to cycle)
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                           plan · Gemini 4 Neon · low`

const sanitizedAgyComposerAsk = `
────────────────────────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                                  Gemini 4 Neon · low`

const sanitizedAgyOnboardingScreen = `Welcome to Antigravity CLI!

Choose your color scheme:
  > terminal
    light
    dark

    [Next]

  ↑/↓ Navigate · enter Confirm`

const sanitizedAgyDialogOverOldPrompt = `
────────────────────────────────────────────────────────────
> Previous user prompt sitting between two horizontal rules

? Pick a color

Question
────────────────────────────────────────────────────────────────────────────────────────────────────

Question 1/1: Pick a color

> 1. Red
  2. Blue
  3. Write-in...

  ↑/↓ Navigate · enter Select · esc Skip
esc to cancel                                                             plan · Gemini 4 Neon · low`

func TestAgyTmuxArgsNeverCombinesIntentWithRemoteControl(t *testing.T) {
	// Without Remote Control, -i carries the opening message and native modes pass straight through.
	plain := AgyTmuxArgs("/srv/agy", "11111111-1111-4111-8111-111111111111", "gemini-4-neon", "high", agy.ModeAcceptEdits, "Check tests", false)
	wantPlain := []string{
		"--gemini_dir=/srv/agy",
		"--conversation", "11111111-1111-4111-8111-111111111111",
		"--model", "gemini-4-neon",
		"--effort", "high",
		"--mode", agy.ModeAcceptEdits,
		"-i", "Check tests",
	}
	if !slices.Equal(plain, wantPlain) {
		t.Fatalf("plain args = %v, want %v", plain, wantPlain)
	}

	// With Remote Control enabled, --remote-control is passed and -i MUST be omitted
	// because -i and --remote-control race inside agy.
	withRC := AgyTmuxArgs("/srv/agy", "", "gemini-4-neon", "low", agy.ModeDefault, "Check tests", true)
	if !slices.Contains(withRC, "--remote-control") {
		t.Fatalf("RC args missing --remote-control: %v", withRC)
	}
	if slices.Contains(withRC, "-i") || slices.Contains(withRC, "--prompt-interactive") || slices.Contains(withRC, "Check tests") {
		t.Fatalf("RC args must never carry -i or opening message alongside --remote-control: %v", withRC)
	}
	// ModeDefault maps to --mode plan at CLI launch, followed by a screen-checked Shift+Tab.
	modeAt := slices.Index(withRC, "--mode")
	if modeAt < 0 || modeAt+1 >= len(withRC) || withRC[modeAt+1] != agy.ModePlan {
		t.Fatalf("ModeDefault args = %v, expected --mode %s", withRC, agy.ModePlan)
	}
}

func TestLaunchedAgyMatchesPanelStartsAndConversation(t *testing.T) {
	const conv = "22222222-2222-4222-8222-222222222222"
	cmd := "env -i sh /run/user/1000/aacpanel-launch-abc/env.sh /usr/local/bin/agy --gemini_dir=/srv/agy --conversation " + conv
	if !LaunchedAgy(cmd, "") {
		t.Errorf("LaunchedAgy(%q, \"\") = false, want true", cmd)
	}
	if !LaunchedAgy(cmd, conv) {
		t.Errorf("LaunchedAgy(%q, %s) = false, want true", cmd, conv)
	}
	if LaunchedAgy(cmd, "33333333-3333-4333-8333-333333333333") {
		t.Errorf("LaunchedAgy matched wrong conversation id")
	}
	if LaunchedAgy("/bin/bash", "") {
		t.Errorf("LaunchedAgy matched a plain shell")
	}
	claudeCmd := "env -i sh /run/user/1000/aacpanel-launch-abc/env.sh /usr/local/bin/claude -n work"
	if LaunchedAgy(claudeCmd, "") {
		t.Errorf("LaunchedAgy matched a claude launch command")
	}
}

func TestRunAgyTmuxConfirmsTrustAndTypesIntentWhenRemoteControlEnabled(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	t.Setenv(terminalAutoEnv, "0")

	wasWait, wasPoll := agyTmuxWait, agyTmuxPoll
	agyTmuxWait, agyTmuxPoll = 3*time.Second, 15*time.Millisecond
	t.Cleanup(func() { agyTmuxWait, agyTmuxPoll = wasWait, wasPoll })

	dir := t.TempDir()
	logPath := filepath.Join(dir, "tmux.log")
	envCopy := filepath.Join(dir, "env.sh")
	statePath := filepath.Join(dir, "state")
	if err := os.WriteFile(statePath, []byte("trust"), 0o600); err != nil {
		t.Fatal(err)
	}
	trustFile := filepath.Join(dir, "trust.txt")
	planFile := filepath.Join(dir, "plan.txt")
	askFile := filepath.Join(dir, "ask.txt")
	for p, body := range map[string]string{
		trustFile: sanitizedAgyTrustScreen,
		planFile:  sanitizedAgyComposerPlan,
		askFile:   sanitizedAgyComposerAsk,
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Fake tmux script: captures the launch env.sh, transitions trust -> plan composer -> ask composer,
	// and logs every command and keystroke.
	tmuxScript := `#!/bin/sh
echo "CMD: $*" >> ` + logPath + `
case "$1" in
  list-sessions)
    exit 1
    ;;
  new-session)
    for a in "$@"; do
      case "$a" in
        *aacpanel-launch-*/env.sh)
          cp "$a" ` + envCopy + ` 2>/dev/null || true
          ;;
      esac
    done
    exit 0
    ;;
  set-option)
    exit 0
    ;;
  list-panes)
    for a in "$@"; do
      case "$a" in
        *pane_dead*) echo "0:0:0"; exit 0 ;;
        *pane_pid*) echo "4242"; exit 0 ;;
      esac
    done
    exit 0
    ;;
  capture-pane)
    st=$(cat ` + statePath + `)
    case "$st" in
      trust) cat ` + trustFile + ` ;;
      plan)  cat ` + planFile + ` ;;
      ask)   cat ` + askFile + ` ;;
    esac
    exit 0
    ;;
  send-keys)
    st=$(cat ` + statePath + `)
    case "$*" in
      *Enter)
        if [ "$st" = "trust" ]; then echo plan > ` + statePath + `; fi
        ;;
      *BTab)
        if [ "$st" = "plan" ]; then echo ask > ` + statePath + `; fi
        ;;
    esac
    exit 0
    ;;
esac
exit 0
`
	fakeTmux := filepath.Join(dir, "tmux")
	if err := os.WriteFile(fakeTmux, []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, fakeTmux)

	agyExe := fakeExecutable(t, "agy", "exit 0")
	home := t.TempDir()
	proj := t.TempDir()
	rc := true
	off := false
	rep, err := Run(context.Background(), Spec{
		Dir:     proj,
		Session: "gem-rc",
		Parent:  "lead",
		Agy: &AgySpec{
			Home:          home,
			Contour:       "personal",
			Transport:     TransportTmux,
			Bin:           agyExe,
			Model:         "gemini-4-neon",
			Effort:        "low",
			Mode:          agy.ModeDefault,
			RemoteControl: &rc,
			PanelTools:    &off,
			Intent:        "Start working",
		},
	})
	if err != nil {
		t.Fatalf("Run tmux agy: %v", err)
	}
	if rep.Transport != TransportTmux || rep.Session != "gem-rc" || rep.Agent != 4242 || rep.Intent != "Start working" {
		t.Fatalf("unexpected report: %+v", rep)
	}

	logged := string(readFile(t, logPath))
	// Must have passed --remote-control and NEVER -i on the CLI.
	var newSessionLine string
	for _, line := range strings.Split(logged, "\n") {
		if strings.HasPrefix(line, "CMD: new-session ") {
			newSessionLine = line
			break
		}
	}
	_, afterAgy, foundAgy := strings.Cut(newSessionLine, agyExe)
	if !foundAgy {
		t.Fatalf("new-session did not invoke agy: %s", newSessionLine)
	}
	if !strings.Contains(afterAgy, "--remote-control") {
		t.Errorf("new-session missing --remote-control: %s", afterAgy)
	}
	if strings.Contains(afterAgy, " -i ") || strings.Contains(afterAgy, "Start working") {
		t.Errorf("new-session must not pass -i or opening intent with --remote-control: %s", afterAgy)
	}
	// Verify order: capture-pane before Enter (trust), BTab (plan -> ask), bracketed paste of intent, Enter.
	iCapture := strings.Index(logged, "CMD: capture-pane")
	iTrustEnter := strings.Index(logged, "CMD: send-keys -t =gem-rc: Enter")
	iBTab := strings.Index(logged, "CMD: send-keys -t =gem-rc: BTab")
	iPaste := strings.Index(logged, agyPasteStart)
	iText := strings.Index(logged, "Start working")
	iPasteEnd := strings.Index(logged, agyPasteEnd)
	if iCapture < 0 || iTrustEnter < iCapture || iBTab < iTrustEnter || iPaste < iBTab || iText < iPaste || iPasteEnd < iText {
		t.Fatalf("unexpected screen-driven key order:\n%s", logged)
	}
	if !strings.Contains(logged, "CMD: set-option -wu -t =gem-rc: remain-on-exit") {
		t.Errorf("remain-on-exit was not released:\n%s", logged)
	}

	// Verify exported env vars for collector/executor identification without touching agy home.
	envText := string(readFile(t, envCopy))
	for _, want := range []string{
		"AACP_SESSION=gem-rc",
		"AACP_CONTOUR=personal",
		"AACP_PARENT=lead",
		"AACP_MCP_OFF=1",
		"AGY_CLI_DISABLE_AUTO_UPDATE=true",
		"BROWSER=true",
	} {
		if !strings.Contains(envText, want) {
			t.Errorf("env.sh missing %q:\n%s", want, envText)
		}
	}
}

func TestRunAgyTmuxDoesNotSendBlindKeysToUnknownScreen(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	t.Setenv(terminalAutoEnv, "0")

	wasWait, wasPoll := agyTmuxWait, agyTmuxPoll
	agyTmuxWait, agyTmuxPoll = 120*time.Millisecond, 15*time.Millisecond
	t.Cleanup(func() { agyTmuxWait, agyTmuxPoll = wasWait, wasPoll })

	dir := t.TempDir()
	logPath := filepath.Join(dir, "tmux.log")
	onboardFile := filepath.Join(dir, "onboard.txt")
	if err := os.WriteFile(onboardFile, []byte(sanitizedAgyOnboardingScreen), 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxScript := `#!/bin/sh
echo "CMD: $*" >> ` + logPath + `
case "$1" in
  list-sessions) exit 1 ;;
  list-panes)
    for a in "$@"; do
      case "$a" in
        *pane_dead*) echo "0:0:0"; exit 0 ;;
        *pane_pid*) echo "4343"; exit 0 ;;
      esac
    done
    ;;
  capture-pane) cat ` + onboardFile + ` ;;
esac
exit 0
`
	fakeTmux := filepath.Join(dir, "tmux")
	if err := os.WriteFile(fakeTmux, []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, fakeTmux)

	agyExe := fakeExecutable(t, "agy", "exit 0")
	rc := true
	rep, err := Run(context.Background(), Spec{
		Dir:     t.TempDir(),
		Session: "gem-onboard",
		Agy: &AgySpec{
			Home:          t.TempDir(),
			Transport:     TransportTmux,
			Bin:           agyExe,
			RemoteControl: &rc,
			Intent:        "Wait for onboarding",
		},
	})
	if err != nil {
		t.Fatalf("expected live return with warning on onboarding screen, got err: %v", err)
	}
	logged := string(readFile(t, logPath))
	if strings.Contains(logged, "CMD: send-keys") {
		t.Fatalf("keys were sent blindly to an unrecognized onboarding screen:\n%s", logged)
	}
	if !slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, "opening message was not sent") }) {
		t.Errorf("expected warning about unsent opening message, got %v", rep.Warnings)
	}
}

func TestRunAgyTmuxDoesNotTypeIntoDialogOverPreviousPrompt(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	t.Setenv(terminalAutoEnv, "0")

	wasWait, wasPoll := agyTmuxWait, agyTmuxPoll
	agyTmuxWait, agyTmuxPoll = 120*time.Millisecond, 15*time.Millisecond
	t.Cleanup(func() { agyTmuxWait, agyTmuxPoll = wasWait, wasPoll })

	dir := t.TempDir()
	logPath := filepath.Join(dir, "tmux.log")
	dialogFile := filepath.Join(dir, "dialog.txt")
	if err := os.WriteFile(dialogFile, []byte(sanitizedAgyDialogOverOldPrompt), 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxScript := `#!/bin/sh
echo "CMD: $*" >> ` + logPath + `
case "$1" in
  list-sessions) exit 1 ;;
  list-panes)
    for a in "$@"; do
      case "$a" in
        *pane_dead*) echo "0:0:0"; exit 0 ;;
        *pane_pid*) echo "4444"; exit 0 ;;
      esac
    done
    ;;
  capture-pane) cat ` + dialogFile + ` ;;
esac
exit 0
`
	fakeTmux := filepath.Join(dir, "tmux")
	if err := os.WriteFile(fakeTmux, []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, fakeTmux)

	agyExe := fakeExecutable(t, "agy", "exit 0")
	rc := true
	rep, err := Run(context.Background(), Spec{
		Dir:     t.TempDir(),
		Session: "gem-dialog",
		Agy: &AgySpec{
			Home:          t.TempDir(),
			Transport:     TransportTmux,
			Bin:           agyExe,
			Mode:          agy.ModeDefault,
			RemoteControl: &rc,
			Intent:        "Do not type into dialog",
		},
	})
	if err != nil {
		t.Fatalf("expected live return with warnings when dialog holds screen, got err: %v", err)
	}
	logged := string(readFile(t, logPath))
	if strings.Contains(logged, "CMD: send-keys") {
		t.Fatalf("launcher mistook a dialog over an old prompt for the composer and sent keys:\n%s", logged)
	}
	if !slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, "plan mode") }) {
		t.Errorf("expected warning about staying in plan mode, got %v", rep.Warnings)
	}
	if !slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, "opening message was not sent") }) {
		t.Errorf("expected warning about unsent opening message, got %v", rep.Warnings)
	}
}

func TestRunAgyTmuxFailsImmediatelyOnDeadPane(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	t.Setenv(terminalAutoEnv, "0")

	wasWait, wasPoll := agyTmuxWait, agyTmuxPoll
	agyTmuxWait, agyTmuxPoll = 2*time.Second, 15*time.Millisecond
	t.Cleanup(func() { agyTmuxWait, agyTmuxPoll = wasWait, wasPoll })

	dir := t.TempDir()
	tmuxScript := `#!/bin/sh
case "$1" in
  list-sessions) exit 1 ;;
  list-panes)
    for a in "$@"; do
      case "$a" in
        *pane_dead*) echo "1:1:0"; exit 0 ;;
      esac
    done
    ;;
  capture-pane) echo "Authentication required: please sign in" ;;
esac
exit 0
`
	fakeTmux := filepath.Join(dir, "tmux")
	if err := os.WriteFile(fakeTmux, []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, fakeTmux)

	agyExe := fakeExecutable(t, "agy", "exit 1")
	_, err := Run(context.Background(), Spec{
		Dir:     t.TempDir(),
		Session: "gem-dead",
		Agy:     &AgySpec{Home: t.TempDir(), Transport: TransportTmux, Bin: agyExe},
	})
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("expected dead-pane error with captured output, got %v", err)
	}
}

func TestAgyCallerResolvesTmuxSessionNameFromEnv(t *testing.T) {
	shortRuntime(t)
	home := t.TempDir()
	const sid = "88888888-8888-4888-8888-888888888888"
	fakeProc(t, fproc{
		pid:  909,
		comm: "agy",
		args: []string{"/usr/local/bin/agy", "--gemini_dir=" + home},
		env:  []string{AgySessionEnvName + "=gem-tmux"},
	})
	meta, _ := json.Marshal(map[string]string{
		"antigravity.google/conversation_id": sid,
		"antigravity.google/artifacts_dir":   filepath.Join(home, "antigravity-cli", "brain", sid),
	})
	b, err := AgyCaller(909, meta)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "gem-tmux" || b.Place.ConfigDir != home || b.SessionID != sid || !b.Agy {
		t.Fatalf("unexpected tmux AgyCaller binding: %+v", b)
	}
}
