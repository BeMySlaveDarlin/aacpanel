package executor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/launcher"
	"aacpanel/internal/stream"
)

// Sanitized golden TUI screens captured from live agy 1.5.25.
const (
	goldenAgyCommandPermit = `
────────────────────────────────────────────────────────────
> Run echo probe-ok using run_command

● Ran (echo probe-ok) (ctrl+o to expand)

Command
────────────────────────────────────────────────────────────────────────────────────────────────────

Requesting permission for:
   echo probe-ok

Run this command?
> 1. Yes, run command
  2. Yes, and always allow in this conversation for commands that start with 'echo'
  3. Yes, and always allow for commands that start with 'echo' (Persist to settings.json)
  4. No, cancel

  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command
esc to cancel                                                                    Gemini 4 Neon · low`

	goldenAgyCreateFilePermit = `
────────────────────────────────────────────────────────────
> Create a file hello.txt containing "hi" using write_file

● Edited 1 file (hello.txt) (ctrl+o to expand)

Create file
────────────────────────────────────────────────────────────────────────────────────────────────────

/srv/proj/app
  1  +  hi

Allow creation of this file?
> 1. Yes, allow creation
  2. No, deny creation

  ↑/↓ Navigate · f full diff
esc to cancel                                                                    Gemini 4 Neon · low`

	goldenAgyTrustDialog = `Accessing workspace:

/srv/proj/app

Do you trust the contents of this project?

Antigravity CLI requires permission to read, edit, and execute files here.

> Yes, I trust this folder
  No, exit

  ↑/↓ Navigate · enter Confirm
                                                                          auto · Gemini 4 Neon · low`

	goldenAgyQuestionSingle = `
────────────────────────────────────────────────────────────
> Call ask_question with one question: "Pick a color", options: Red, Blue.

? Pick a color

Question
────────────────────────────────────────────────────────────────────────────────────────────────────

Question 1/1: Pick a color

> 1. Red
  2. Blue
  3. Write-in...

  ↑/↓ Navigate · enter Select · esc Skip
esc to cancel                                                                    Gemini 4 Neon · low`

	goldenAgyQuestionMulti = `
? Pick fruits
Question
────────────────────────────────────────────────────────────────────────────────────────────────────
Question 1/1: Pick fruits
> 1. [ ] Apple
  2. [ ] Banana
  3. Write-in...
  ↑/↓ Navigate · space Toggle · enter Submit · esc Skip
esc to cancel                                                                    Gemini 4 Neon · low`

	goldenAgyWorkingComposer = `
? Pick a color
> Blue
⣾  Working...
────────────────────────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────────────────────────
esc to cancel                                                                    Gemini 4 Neon · low`

	goldenAgyIdleDefault = `
────────────────────────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                                  Gemini 4 Neon · low`

	goldenAgyIdlePlan = `
────────────────────────────────────────────────────────────────────────────────────────────────────
> Plan mode: research & plan only (shift+tab to cycle)
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                           plan · Gemini 4 Neon · low`

	goldenAgyIdleAcceptEdits = `
────────────────────────────────────────────────────────────────────────────────────────────────────
> Accept-edits mode: file edits auto-approved (shift+tab to cycle)
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                  accept-edits · Gemini 4 Neon · high`

	goldenAgyIdleAuto = `
────────────────────────────────────────────────────────────────────────────────────────────────────
> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)
────────────────────────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                                           auto · Gemini 4 Neon · low`

	goldenAgyUnknownConfig = `
  Animation Speed              medium
  Color Scheme                 terminal
  Sandbox Mode                 off
  [1-15 of 22 items]
Keyboard: ↑/↓ Navigate  ←/→ Change  enter Select  esc Clear Search/Exit
                                                                 accept-edits · Gemini 4 Neon · high`
)

func TestAgyTUIParserAgainstCapturedGoldens(t *testing.T) {
	// 1. Command permission dialog.
	p := agyPermissionFor(goldenAgyCommandPermit)
	if p == nil || p.Unknown {
		t.Fatalf("Command dialog = %+v, want known permission", p)
	}
	if p.Tool != "Command" {
		t.Errorf("Tool = %q, want Command", p.Tool)
	}
	if !strings.Contains(strings.Join(p.Action, "\n"), "echo probe-ok") {
		t.Errorf("Action = %v, missing echo probe-ok", p.Action)
	}
	if len(p.Options) != 4 {
		t.Fatalf("Options = %+v, want 4", p.Options)
	}
	wantLasting := []bool{false, true, true, false}
	for i, want := range wantLasting {
		if p.Options[i].N != i+1 || p.Options[i].Lasting != want {
			t.Errorf("option %d = %+v, want N=%d Lasting=%v", i, p.Options[i], i+1, want)
		}
	}

	// 2. Create file permission dialog.
	cf := agyPermissionFor(goldenAgyCreateFilePermit)
	if cf == nil || cf.Unknown || cf.Tool != "Create file" || len(cf.Options) != 2 {
		t.Fatalf("Create file dialog = %+v", cf)
	}
	if cf.Options[0].Lasting || cf.Options[1].Lasting {
		t.Errorf("Create file options lasting = %+v, want both false", cf.Options)
	}

	// 3. Workspace trust dialog.
	tr := agyPermissionFor(goldenAgyTrustDialog)
	if tr == nil || tr.Unknown || tr.Tool != "Workspace trust" || len(tr.Options) != 2 {
		t.Fatalf("Workspace trust dialog = %+v", tr)
	}
	if !tr.Options[0].Lasting || tr.Options[1].Lasting {
		t.Errorf("Workspace trust options lasting = %+v, want [true, false]", tr.Options)
	}

	// 4. Question dialogs (single & multi): parsed by parseAgyQuestion, NOT Unknown permission.
	qs, ok := parseAgyQuestion(goldenAgyQuestionSingle)
	if !ok || qs.Multi || qs.Text != "Pick a color" || !slices.Equal(qs.Options, []string{"Red", "Blue"}) || qs.WriteInN != 3 {
		t.Fatalf("single question = %+v (ok=%v)", qs, ok)
	}
	if got := agyPermissionFor(goldenAgyQuestionSingle); got != nil {
		t.Errorf("Question dialog misclassified as permission: %+v", got)
	}
	qm, ok := parseAgyQuestion(goldenAgyQuestionMulti)
	if !ok || !qm.Multi || qm.Text != "Pick fruits" || !slices.Equal(qm.Options, []string{"Apple", "Banana"}) || qm.WriteInN != 3 {
		t.Fatalf("multi question = %+v (ok=%v)", qm, ok)
	}

	// 5. Working composer (has "esc to cancel" at bottom!) MUST NOT trigger Unknown dialog.
	if !agy.ComposerOnScreen(goldenAgyWorkingComposer) || !agy.WorkingOnScreen(goldenAgyWorkingComposer) {
		t.Fatalf("working composer detection failed")
	}
	if got := agyPermissionFor(goldenAgyWorkingComposer); got != nil {
		t.Fatalf("working composer falsely reported permission/unknown dialog: %+v", got)
	}

	// 6. Status bar parsing across all 4 modes.
	for name, tc := range map[string]struct {
		screen              string
		mode, model, effort string
	}{
		"default":      {goldenAgyIdleDefault, agy.ModeDefault, "gemini-4-neon", "low"},
		"plan":         {goldenAgyIdlePlan, agy.ModePlan, "gemini-4-neon", "low"},
		"accept-edits": {goldenAgyIdleAcceptEdits, agy.ModeAcceptEdits, "gemini-4-neon", "high"},
		"auto":         {goldenAgyIdleAuto, agy.ModeAuto, "gemini-4-neon", "low"},
	} {
		mode, model, effort, ok := agy.ParseStatusBar(tc.screen)
		if !ok || mode != tc.mode || model != tc.model || effort != tc.effort {
			t.Errorf("%s status bar = (%q, %q, %q, %v), want (%q, %q, %q, true)",
				name, mode, model, effort, ok, tc.mode, tc.model, tc.effort)
		}
	}

	// 7. Unknown non-composer screen returns Unknown: true + Raw.
	unk := agyPermissionFor(goldenAgyUnknownConfig)
	if unk == nil || !unk.Unknown || len(unk.Raw) == 0 {
		t.Fatalf("unknown config screen = %+v, want Unknown: true with Raw lines", unk)
	}
}

type agyTmuxStand struct {
	proc       string
	home       string
	dir        string
	sid        string
	pid        int
	tmuxPID    int
	screenFile string
	keyLog     string
	clients    string
}

func setupAgyTmuxStand(t *testing.T, name, sid, screen string, extraArgs ...string) agyTmuxStand {
	t.Helper()
	wasPoll, wasPause, wasWait, wasFree := pastePoll, keyPause, arriveWait, freeWait
	pastePoll, keyPause, arriveWait, freeWait = 10*time.Millisecond, 10*time.Millisecond, 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() {
		pastePoll, keyPause, arriveWait, freeWait = wasPoll, wasPause, wasWait, wasFree
	})

	rt, err := os.MkdirTemp("/tmp", "agytmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	t.Setenv(registry.RegistryEnv, "")

	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	home := t.TempDir()
	root, dir := launchDir(t, "proj")
	t.Setenv(projectRootsEnv, root)

	const tmuxPID, agyPID = 4100, 4101
	writeAgyFakeProc(t, proc, tmuxPID, 1, "tmux: server", "100", "", []string{"tmux", "new-session", "-d"}, nil, nil)

	var fds []string
	if sid != "" {
		lock := filepath.Join(home, "antigravity-cli", "presence", sid+".lock")
		if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		fds = append(fds, lock)
	}
	args := append([]string{"/usr/local/bin/agy", "--gemini_dir=" + home, "--model", "gemini-4-neon", "--effort", "low", "--mode", "plan"}, extraArgs...)
	writeAgyFakeProc(t, proc, agyPID, tmuxPID, "agy", "200", dir, args, []string{
		launcher.AgySessionEnvName + "=" + name,
		launcher.AgyContourEnvName + "=personal",
		launcher.ParentEnv + "=lead",
	}, fds)

	work := t.TempDir()
	screenFile := filepath.Join(work, "screen.txt")
	keyLog := filepath.Join(work, "keys.log")
	clientsFile := filepath.Join(work, "clients.txt")
	if err := os.WriteFile(screenFile, []byte(screen), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clientsFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	startCmd := "env -i sh /run/user/1000/aacpanel-launch-xyz/env.sh /usr/local/bin/agy --gemini_dir=" + home
	script := `#!/bin/sh
if [ "$1" = "-L" ]; then exit 1; fi
case "$1" in
  list-panes)
    echo "` + strconv.Itoa(agyPID) + ` ` + name + `:0.0"
    ;;
  capture-pane)
    cat ` + screenFile + `
    ;;
  load-buffer)
    body=$(cat)
    printf 'LOAD:%s\n' "$body" >> ` + keyLog + `
    ;;
  paste-buffer)
    echo "PASTE:$*" >> ` + keyLog + `
    ;;
  send-keys)
    echo "KEY:$*" >> ` + keyLog + `
    ;;
  display)
    case "$*" in
      *pane_start_command*) echo "` + startCmd + `" ;;
      *pane_current_path*) echo "` + dir + `" ;;
    esac
    ;;
  list-clients)
    cat ` + clientsFile + `
    ;;
  detach-client|kill-session)
    echo "TMUX:$*" >> ` + keyLog + `
    ;;
esac
exit 0
`
	fakeTmux := filepath.Join(work, "tmux")
	if err := os.WriteFile(fakeTmux, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, fakeTmux)
	return agyTmuxStand{
		proc: proc, home: home, dir: dir, sid: sid,
		pid: agyPID, tmuxPID: tmuxPID,
		screenFile: screenFile, keyLog: keyLog, clients: clientsFile,
	}
}

func writeAgyFakeProc(t *testing.T, proc string, pid, ppid int, comm, start, cwd string, args, env, fds []string) {
	t.Helper()
	d := filepath.Join(proc, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(d, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(d, "comm"), []byte(comm+"\n"), 0o600)
	stat := strconv.Itoa(pid) + " (" + comm + ") S " + strconv.Itoa(ppid) + " " + strings.Repeat("0 ", 17) + start + " 0\n"
	_ = os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o600)
	_ = os.WriteFile(filepath.Join(d, "cmdline"), []byte(strings.Join(args, "\x00")+"\x00"), 0o600)
	if len(env) > 0 {
		_ = os.WriteFile(filepath.Join(d, "environ"), []byte(strings.Join(env, "\x00")+"\x00"), 0o600)
	} else {
		_ = os.WriteFile(filepath.Join(d, "environ"), nil, 0o600)
	}
	if cwd != "" {
		_ = os.Symlink(cwd, filepath.Join(d, "cwd"))
	}
	for i, target := range fds {
		_ = os.Symlink(target, filepath.Join(d, "fd", strconv.Itoa(i+3)))
	}
}

func TestAgyTmuxSendStopDialogsAndClose(t *testing.T) {
	stand := setupAgyTmuxStand(t, "gem-t", testAgySID, goldenAgyIdleDefault)
	e := New(nil, "")
	e.poll, e.soft = 10*time.Millisecond, 200*time.Millisecond

	// 1. SessionSend uses tmux load-buffer + paste-buffer + Enter.
	rSend := req(action.SessionSend, "gem-t")
	rSend.Text = "hello tmux"
	detail, err := e.Execute(context.Background(), rSend)
	if err != nil {
		t.Fatalf("SessionSend: %v", err)
	}
	if !strings.Contains(detail, "typed into gem-t") {
		t.Errorf("SessionSend detail = %q", detail)
	}
	logged := readText(t, stand.keyLog)
	if !strings.Contains(logged, "LOAD:hello tmux") || !strings.Contains(logged, "PASTE:paste-buffer -p -d") {
		t.Fatalf("expected load-buffer + paste-buffer in log:\n%s", logged)
	}

	// 2. SessionSend refuses when a dialog holds the screen (no blind typing).
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyCommandPermit), 0o600)
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	if _, err := e.Execute(context.Background(), rSend); err == nil || !strings.Contains(err.Error(), "not its composer") {
		t.Fatalf("SessionSend on open dialog = %v, want refusal", err)
	}
	if got := readText(t, stand.keyLog); got != "" {
		t.Fatalf("SessionSend typed into an open dialog: %q", got)
	}

	// 3. SessionPermit on Command dialog presses single digit "1" WITHOUT Enter.
	perm, err := e.Permission(context.Background(), "gem-t")
	if err != nil || perm == nil || perm.Unknown {
		t.Fatalf("Permission on Command dialog = %+v, %v", perm, err)
	}
	rPermit := req(action.SessionPermit, "gem-t")
	rPermit.Permit = &action.Permit{Option: 1, Fingerprint: perm.Fingerprint, Tail: perm.Tail}
	if _, err := e.Execute(context.Background(), rPermit); err != nil {
		t.Fatalf("SessionPermit: %v", err)
	}
	logged = readText(t, stand.keyLog)
	if !strings.Contains(logged, "KEY:send-keys -t gem-t:0.0 -l -- 1") {
		t.Fatalf("expected single digit 1, got:\n%s", logged)
	}
	if strings.Contains(logged, "\r") || strings.Contains(logged, "Enter") {
		t.Fatalf("agy numbered permission must NOT send Enter after digit:\n%s", logged)
	}

	// 4. Unknown dialog returns Unknown: true + Raw and SessionPermit refuses without sending keys.
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyUnknownConfig), 0o600)
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	unk, err := e.Permission(context.Background(), "gem-t")
	if err != nil || unk == nil || !unk.Unknown {
		t.Fatalf("Permission on unknown dialog = %+v, %v", unk, err)
	}
	if _, err := e.Execute(context.Background(), rPermit); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Fatalf("SessionPermit on Unknown dialog = %v, want refusal", err)
	}
	if got := readText(t, stand.keyLog); got != "" {
		t.Fatalf("keys sent blindly into Unknown dialog: %q", got)
	}

	// 5. Question single-select sends ONLY digit "2" (no Enter); multi-select sends "1", "2", THEN Enter.
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyQuestionSingle), 0o600)
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	rAns := req(action.SessionAnswer, "gem-t")
	rAns.Answer = &action.Answer{AskID: "agy-ask-5", Picks: [][]int{{2}}}
	if _, err := e.Execute(context.Background(), rAns); err != nil {
		t.Fatalf("single-select SessionAnswer: %v", err)
	}
	logged = readText(t, stand.keyLog)
	if strings.TrimSpace(logged) != "KEY:send-keys -t gem-t:0.0 -l -- 2" {
		t.Fatalf("single-select should send only digit 2, got:\n%s", logged)
	}

	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyQuestionMulti), 0o600)
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	rAnsMulti := req(action.SessionAnswer, "gem-t")
	rAnsMulti.Answer = &action.Answer{AskID: "agy-ask-9", Picks: [][]int{{1, 2}}}
	if _, err := e.Execute(context.Background(), rAnsMulti); err != nil {
		t.Fatalf("multi-select SessionAnswer: %v", err)
	}
	logged = readText(t, stand.keyLog)
	if !strings.Contains(logged, "KEY:send-keys -t gem-t:0.0 -l -- 1") ||
		!strings.Contains(logged, "KEY:send-keys -t gem-t:0.0 -l -- 2") ||
		!strings.Contains(logged, "KEY:send-keys -t gem-t:0.0 -l -- \r") {
		t.Fatalf("multi-select expected digits 1, 2 and Enter, got:\n%s", logged)
	}

	// 5b. Free-text write-in answer on tmux is refused before sending any key.
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyQuestionSingle), 0o600)
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	rWriteIn := req(action.SessionAnswer, "gem-t")
	rWriteIn.Answer = &action.Answer{AskID: "agy-ask-5", Picks: [][]int{{}}, Texts: []string{"Green"}}
	if _, err := e.Execute(context.Background(), rWriteIn); err == nil || !strings.Contains(err.Error(), "Terminal tab") {
		t.Fatalf("write-in SessionAnswer on tmux = %v, want Terminal tab refusal", err)
	}
	if got := readText(t, stand.keyLog); got != "" {
		t.Fatalf("write-in answer sent keys into tmux: %q", got)
	}

	// 5c. A round with a question skipped is refused before its first digit.
	_ = os.WriteFile(stand.screenFile, []byte(strings.ReplaceAll(goldenAgyQuestionSingle, "Question 1/1", "Question 1/2")), 0o600)
	rSkip := req(action.SessionAnswer, "gem-t")
	rSkip.Answer = &action.Answer{AskID: "agy-ask-5", Picks: [][]int{{2}, {}}}
	if _, err := e.Execute(context.Background(), rSkip); err == nil || !strings.Contains(err.Error(), "question 2 has no answer") {
		t.Fatalf("a skipped question on tmux = %v, want a refusal that names it", err)
	}
	if got := readText(t, stand.keyLog); got != "" {
		t.Fatalf("a round with a question skipped sent keys into tmux: %q", got)
	}

	// 6. SessionStop sends Escape.
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	if _, err := e.Execute(context.Background(), req(action.SessionStop, "gem-t")); err != nil {
		t.Fatalf("SessionStop: %v", err)
	}
	if !strings.Contains(readText(t, stand.keyLog), "KEY:send-keys -t gem-t:0.0 -l -- \x1b") {
		t.Fatalf("SessionStop did not send Escape")
	}

	// 7. Window reports open/closed based on foreign clients.
	win, err := e.Window(context.Background(), "gem-t")
	if err != nil || win == nil || win.Open {
		t.Fatalf("Window without foreign clients = %+v, %v", win, err)
	}
	_ = os.WriteFile(stand.clients, []byte("/dev/pts/9 99999\n"), 0o600)
	win, err = e.Window(context.Background(), "gem-t")
	if err != nil || win == nil || !win.Open {
		t.Fatalf("Window with foreign client = %+v, %v", win, err)
	}

	// 8. SessionClose sends SIGTERM and kills the panel-launched tmux session.
	var signaled syscall.Signal
	dead := false
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		if pid != stand.pid {
			return syscall.ESRCH
		}
		if sig == syscall.SIGTERM {
			signaled = sig
			dead = true
			return nil
		}
		if sig == 0 && dead {
			return syscall.ESRCH
		}
		return nil
	}
	_ = os.WriteFile(stand.keyLog, nil, 0o600)
	if _, err := e.Execute(context.Background(), req(action.SessionClose, "gem-t")); err != nil {
		t.Fatalf("SessionClose: %v", err)
	}
	if signaled != syscall.SIGTERM {
		t.Errorf("signaled = %v, want SIGTERM", signaled)
	}
	if !strings.Contains(readText(t, stand.keyLog), "TMUX:kill-session -t =gem-t") {
		t.Errorf("SessionClose did not kill panel-launched tmux session:\n%s", readText(t, stand.keyLog))
	}
}

func TestAgySwitchStreamToTmuxPreservesSettings(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem-s")
	f.state.Model = "gemini-4-neon"
	f.state.Effort = "high"
	f.state.Mode = agy.ModeAcceptEdits
	f.state.Parent = "lead"
	f.writeSummary()

	if err := stream.KeepOpened(testAgySID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: testAgySID2},
		Session:      "gem-s", SessionID: testAgySID, Agent: agy.Agent, Profile: "personal",
	}); err != nil {
		t.Fatal(err)
	}

	// Guard: busy holder refuses switch.
	e := New(nil, "")
	e.poll, e.soft = 10*time.Millisecond, 500*time.Millisecond
	f.mu.Lock()
	f.state.Busy = true
	f.mu.Unlock()
	rBusy := req(action.SessionSwitch, "gem-s")
	rBusy.Switch = &action.Switch{To: action.SwitchConsole}
	if _, err := e.Execute(context.Background(), rBusy); err == nil || !strings.Contains(err.Error(), "answering right now") {
		t.Fatalf("busy ACP switch = %v, want refusal", err)
	}
	f.mu.Lock()
	f.state.Busy = false
	f.mu.Unlock()

	// Capture launcher Spec handed to -launch when switching stream -> tmux.
	specFile := filepath.Join(t.TempDir(), "launched-spec.json")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := `#!/bin/sh
cat > ` + specFile + `
printf '{"session":"gem-s","dir":"` + f.cwd + `","agent":5151,"transport":"tmux","conversation":"` + testAgySID + `"}\n'
`
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)
	t.Setenv(projectRootsEnv, filepath.Dir(f.cwd))

	// Use a real short-lived sleeper as the holder PID so agy.ByName sees an
	// alive holder and waitAgyGone observes it exit on OpClose.
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sleeper.Process.Kill()
		_ = sleeper.Wait()
	})
	holderPID := sleeper.Process.Pid
	f.holder = holderPID
	f.state.Holder = holderPID
	writeFakeProcStat(t, f.proc, holderPID, "aacpanel-exec", "12340")
	f.writeSummary()
	f.onClose = func(agy.Request) {
		_ = sleeper.Process.Kill()
		_ = sleeper.Wait()
		_ = os.RemoveAll(filepath.Join(f.proc, strconv.Itoa(f.child)))
		_ = os.RemoveAll(filepath.Join(f.proc, strconv.Itoa(holderPID)))
	}

	rSw := req(action.SessionSwitch, "gem-s")
	rSw.Switch = &action.Switch{To: action.SwitchConsole}
	rSw.Project = &action.Project{
		Path: f.cwd, Session: "gem-s", Contour: "personal",
		Launch: json.RawMessage(`{"agent":"agy","agyRemoteControl":true,"intent":"ignored on switch"}`),
	}
	detail, err := e.Execute(context.Background(), rSw)
	if err != nil {
		t.Fatalf("stream -> tmux switch failed: %v", err)
	}
	if !strings.Contains(detail, "moved to tmux") || !strings.Contains(detail, "gemini-4-neon") ||
		!strings.Contains(detail, "high") || !strings.Contains(detail, "accept-edits") {
		t.Errorf("switch detail = %q", detail)
	}

	var got launcher.Spec
	if err := json.Unmarshal([]byte(readText(t, specFile)), &got); err != nil {
		t.Fatalf("parse launched spec: %v", err)
	}
	if got.Resume != testAgySID || got.IntentKey != "" || got.Parent != "lead" {
		t.Errorf("switched spec identity = %+v", got)
	}
	if got.Agy == nil || got.Agy.Transport != launcher.TransportTmux ||
		got.Agy.Model != "gemini-4-neon" || got.Agy.Effort != "high" || got.Agy.Mode != agy.ModeAcceptEdits ||
		got.Agy.RemoteControl == nil || !*got.Agy.RemoteControl || got.Agy.Intent != "" {
		t.Errorf("switched AgySpec = %+v, want tmux + gemini-4-neon/high/accept-edits + RC=true + no intent", got.Agy)
	}
}

func TestAgySwitchTmuxToStreamPreservesLiveScreenSettings(t *testing.T) {
	// Process started with --mode plan --effort low, then user changed live session
	// in tmux to accept-edits · Gemini 4 Neon · high (shown on the status bar).
	stand := setupAgyTmuxStand(t, "gem-m", testAgySID, goldenAgyIdleAcceptEdits)
	e := New(nil, "")
	e.poll, e.soft = 10*time.Millisecond, 500*time.Millisecond

	// Guard 1: foreign desktop window attached -> refused.
	_ = os.WriteFile(stand.clients, []byte("/dev/pts/8 88888\n"), 0o600)
	rSw := req(action.SessionSwitch, "gem-m")
	rSw.Switch = &action.Switch{To: action.SwitchStream}
	rSw.Project = &action.Project{Path: stand.dir, Session: "gem-m", Contour: "personal",
		Launch: json.RawMessage(`{"agent":"agy","agyTransport":"tmux","intent":"ignored"}`)}
	if _, err := e.Execute(context.Background(), rSw); err == nil || !strings.Contains(err.Error(), "window on the host") {
		t.Fatalf("switch with open host window = %v, want refusal", err)
	}
	_ = os.WriteFile(stand.clients, nil, 0o600)

	// Guard 2: working turn -> refused.
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyWorkingComposer), 0o600)
	if _, err := e.Execute(context.Background(), rSw); err == nil || !strings.Contains(err.Error(), "answering right now") {
		t.Fatalf("switch while working = %v, want refusal", err)
	}
	_ = os.WriteFile(stand.screenFile, []byte(goldenAgyIdleAcceptEdits), 0o600)

	// Perform switch tmux -> stream.
	specFile := filepath.Join(t.TempDir(), "launched-stream-spec.json")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := `#!/bin/sh
cat > ` + specFile + `
printf '{"session":"gem-m","dir":"` + stand.dir + `","agent":6262,"transport":"stream","conversation":"` + testAgySID + `"}\n'
`
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)

	dead := false
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		if pid != stand.pid {
			return syscall.ESRCH
		}
		if sig == syscall.SIGTERM {
			dead = true
			return nil
		}
		if sig == 0 && dead {
			return syscall.ESRCH
		}
		return nil
	}

	detail, err := e.Execute(context.Background(), rSw)
	if err != nil {
		t.Fatalf("tmux -> stream switch failed: %v", err)
	}
	if !strings.Contains(detail, "moved to the stream") || !strings.Contains(detail, "gemini-4-neon") ||
		!strings.Contains(detail, "high") || !strings.Contains(detail, "accept-edits") {
		t.Errorf("switch detail = %q", detail)
	}

	var got launcher.Spec
	if err := json.Unmarshal([]byte(readText(t, specFile)), &got); err != nil {
		t.Fatalf("parse launched spec: %v", err)
	}
	if got.Resume != testAgySID || got.IntentKey != "" || got.Parent != "lead" {
		t.Errorf("switched spec identity = %+v", got)
	}
	if got.Agy == nil || got.Agy.Transport != launcher.TransportStream ||
		got.Agy.Model != "gemini-4-neon" || got.Agy.Effort != "high" || got.Agy.Mode != agy.ModeAcceptEdits ||
		got.Agy.Intent != "" {
		t.Errorf("switched AgySpec = %+v, want stream + gemini-4-neon/high/accept-edits + no intent", got.Agy)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}
